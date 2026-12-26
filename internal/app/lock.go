package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"muxgrove/internal/cli"
)

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

func acquireLock(cctx *cli.Context, name string) (*flock.Flock, error) {
	dir := cctx.LockDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	fl := flock.New(filepath.Join(dir, shortHash(name)+".lock"))
	deadline := time.Now().Add(8 * time.Second)
	for {
		locked, err := fl.TryLock()
		if err == nil && locked {
			return fl, nil
		}
		if time.Now().After(deadline) {
			return nil, cli.NewError(cli.CodeConflict, fmt.Sprintf("timed out acquiring lock for %s (another operation in progress)", name), cli.ExitConflict)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
