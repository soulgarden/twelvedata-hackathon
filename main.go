package main

import (
	"log/slog"
	"os"

	"github.com/soulgarden/twelvedata-hackathon/cmd"
)

func main() {
	if err := cmd.Execute(); err != nil {
		slog.Error("engine exited", "reason", err)
		os.Exit(1)
	}
}
