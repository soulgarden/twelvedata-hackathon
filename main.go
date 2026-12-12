package main

import (
	"log/slog"
	"os"

	"github.com/soulgarden/twelvedata-hackathon/cmd"
)

const (
	engineExitedMessage = "engine exited"
	logReasonKey        = "reason"
)

func main() {
	if err := cmd.Execute(); err != nil {
		slog.Error(engineExitedMessage, logReasonKey, err)
		os.Exit(1)
	}
}
