package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"muxgrove/internal/cli"
	"muxgrove/internal/store"
	"muxgrove/internal/tmux"
)

// HookEvent contains ONLY whitelisted metadata fields. Prompt bodies, last_assistant_message,
// tool_input, message and transcripts are deliberately never decoded or stored.
type HookEvent struct {
	SessionID        string `json:"session_id"`
	CWD              string `json:"cwd"`
	HookEventName    string `json:"hook_event_name"`
	Source           string `json:"source,omitempty"`
	TurnID           string `json:"turn_id,omitempty"`
	AgentID          string `json:"agent_id,omitempty"`
	AgentType        string `json:"agent_type,omitempty"`
	NotificationType string `json:"notification_type,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

func ParseHookEvent(raw []byte) (HookEvent, error) {
	var ev HookEvent
	if len(raw) == 0 {
		return ev, errors.New("empty hook payload")
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		return ev, fmt.Errorf("invalid hook JSON: %w", err)
	}
	if len(raw) > 1<<20 {
		return ev, errors.New("hook payload too large")
	}
	return ev, nil
}

// ClassifyEvent maps whitelisted fields to status; subagent events are separated
// from the main task so SubagentStop never marks the main agent waiting/done.
func ClassifyEvent(ev HookEvent) (status string, isSubagent bool, updateConvID bool) {
	name := ev.HookEventName
	isSub := strings.HasPrefix(name, "Subagent") || ev.AgentID != ""
	if isSub {
		return "", true, false
	}
	switch name {
	case "SessionStart":
		return "idle", false, ev.SessionID != ""
	case "UserPromptSubmit", "PreToolUse", "PostToolUse":
		return "working", false, ev.SessionID != ""
	case "Notification", "PermissionRequest":
		return "waiting", false, ev.SessionID != ""
	case "Stop":
		// Main turn ended -> agent is waiting for next user input.
		return "waiting", false, ev.SessionID != ""
	case "Interrupt":
		return "idle", false, ev.SessionID != ""
	case "SessionEnd":
		// Keep conversation ID for exact resume later; status reflects ended session.
		return "stopped", false, false
	default:
		return "unknown", false, false
	}
}

type EventContext struct {
	WorkspaceID string
	Socket      string
	Role        string
	Provider    string
	PaneID      string
	Generation  string
	SessionID   string // tmux session ID verified
	EventTime   int64  // optional explicit event timestamp (ms)
}

type EventOutcome struct {
	Accepted       bool                     `json:"accepted"`
	Ignored        bool                     `json:"ignored,omitempty"`
	IsSubagent     bool                     `json:"is_subagent,omitempty"`
	Reason         string                   `json:"reason,omitempty"`
	Outcome        string                   `json:"outcome,omitempty"`
	Status         string                   `json:"status"`
	Role           string                   `json:"role"`
	Provider       string                   `json:"provider"`
	ConversationID string                   `json:"conversation_id,omitempty"`
	Write          *store.EventWriteOutcome `json:"write,omitempty"`
}

// HandleHookEvent validates that the event belongs to the current verified binding,
// role pane and generation, then records whitelisted fields in SQLite.
func HandleHookEvent(ctx context.Context, st *store.Store, tc *tmux.Client, ec EventContext, raw []byte) (*EventOutcome, error) {
	ev, err := ParseHookEvent(raw)
	if err != nil {
		return nil, cli.NewError(cli.CodeInvalidInput, "invalid hook event JSON: "+err.Error(), cli.ExitInvalid)
	}
	if ev.HookEventName == "" {
		return nil, cli.NewError(cli.CodeInvalidInput, "hook payload missing hook_event_name", cli.ExitInvalid)
	}
	provider := ec.Provider
	if provider == "" {
		if strings.Contains(ec.Role, "codex") {
			provider = "codex"
		} else {
			provider = "claude"
		}
	}

	// Verify binding on socket (KTD7: only accept events matching current binding or tagged window).
	binding, err := st.GetBinding(ctx, ec.WorkspaceID, ec.Socket)
	if err == nil && binding != nil && binding.Status == "active" {
		if ec.Generation != "" && ec.Generation != binding.Generation {
			return &EventOutcome{Accepted: false, Ignored: true, Reason: "generation mismatch with current binding", Status: "unknown", Role: ec.Role, Provider: provider}, nil
		}
		if ec.PaneID != "" {
			if boundPane, ok := binding.Panes[ec.Role]; ok && boundPane != "" && boundPane != ec.PaneID {
				return &EventOutcome{Accepted: false, Ignored: true, Reason: "pane does not match bound role pane", Status: "unknown", Role: ec.Role, Provider: provider}, nil
			}
		}
		// Verify tmux session itself is live when server reachable (avoid stale pane events from dead session).
		if tc != nil && ec.SessionID != "" {
			sessions, err := tmux.ListManagedSessions(ctx, tc)
			if err == nil {
				foundLive := false
				for _, s := range sessions {
					if s.ID == ec.SessionID && s.Generation == binding.Generation {
						foundLive = true
					}
				}
				if !foundLive {
					return &EventOutcome{Accepted: false, Ignored: true, Reason: "tmux session not live at binding generation", Status: "unknown", Role: ec.Role, Provider: provider}, nil
				}
			}
		}
	} else {
		// Window-mode environments live inside shared sessions without a session binding;
		// verify live tagged window, generation and pane membership instead.
		if tc == nil {
			return &EventOutcome{Accepted: false, Ignored: true, Reason: "no active binding on socket", Status: "unknown", Role: ec.Role, Provider: provider}, nil
		}
		winEnv, werr := tmux.ResolveWindowEnvironment(ctx, tc, ec.WorkspaceID)
		if werr != nil || winEnv == nil {
			return &EventOutcome{Accepted: false, Ignored: true, Reason: "no active binding or managed window on socket", Status: "unknown", Role: ec.Role, Provider: provider}, nil
		}
		if ec.Generation != "" && ec.Generation != winEnv.Generation {
			return &EventOutcome{Accepted: false, Ignored: true, Reason: "generation mismatch with managed window", Status: "unknown", Role: ec.Role, Provider: provider}, nil
		}
		if ec.PaneID != "" {
			knownPane := false
			for _, p := range winEnv.PaneList {
				if p.ID == ec.PaneID {
					knownPane = true
					if p.Role != "" && p.Role != ec.Role {
						return &EventOutcome{Accepted: false, Ignored: true, Reason: "pane role does not match managed window pane", Status: "unknown", Role: ec.Role, Provider: provider}, nil
					}
				}
			}
			if !knownPane {
				return &EventOutcome{Accepted: false, Ignored: true, Reason: "pane does not belong to managed window", Status: "unknown", Role: ec.Role, Provider: provider}, nil
			}
		}
		if ec.SessionID != "" && ec.SessionID != winEnv.SessionID {
			return &EventOutcome{Accepted: false, Ignored: true, Reason: "window belongs to a different session", Status: "unknown", Role: ec.Role, Provider: provider}, nil
		}
		ec.SessionID = winEnv.SessionID
		if ec.Generation == "" {
			ec.Generation = winEnv.Generation
		}
		binding = &store.Binding{
			WorkspaceID: ec.WorkspaceID, Socket: ec.Socket, Generation: winEnv.Generation,
			SessionID: winEnv.SessionID, Status: "active", Panes: winEnv.Panes,
		}
	}

	status, isSub, updateConv := ClassifyEvent(ev)
	out := &EventOutcome{IsSubagent: isSub, Role: ec.Role, Provider: provider}
	if isSub {
		out.Accepted = false
		out.Ignored = true
		out.Reason = "subagent event isolated from main task status"
		out.Status = status
		// Return current main conversation ID without mutating it.
		if cur, err := st.GetConversation(ctx, ec.WorkspaceID, ec.Socket, provider, ec.Role); err == nil {
			out.ConversationID = cur.ConversationID
			out.Status = cur.Status
		}
		return out, nil
	}

	eventTime := ec.EventTime
	if eventTime == 0 {
		eventTime = time.Now().UnixMilli()
	}
	dedupSum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s|%d|%s", provider, ev.HookEventName, ev.SessionID, ev.TurnID, eventTime, ev.AgentID)))
	dedupKey := hex.EncodeToString(dedupSum[:])

	convID := ""
	if updateConv {
		convID = ev.SessionID
	}
	write, err := st.RecordConversationEvent(ctx, &store.Conversation{
		WorkspaceID: ec.WorkspaceID, Socket: ec.Socket, Provider: provider, Role: ec.Role,
		ConversationID: convID, Status: status, EventAt: eventTime,
		Generation: binding.Generation, PaneID: ec.PaneID, LastEvent: ev.HookEventName,
	}, dedupKey)
	if err != nil {
		return nil, err
	}
	out.Accepted = write.Outcome != "stale_ignored"
	out.Outcome = write.Outcome
	out.Write = write
	out.ConversationID = write.Conversation.ConversationID
	out.Status = write.Conversation.Status
	return out, nil
}
