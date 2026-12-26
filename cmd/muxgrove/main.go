package main

import (
	"context"
	"os"

	"muxgrove/internal/app"
	"muxgrove/internal/cli"
	"muxgrove/internal/tui"
)

func main() {
	app.SetPickRunner(func(ctx context.Context, cctx *cli.Context, args []string) error {
		return tui.Run(ctx, cctx, args)
	})
	os.Exit(app.Execute(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
