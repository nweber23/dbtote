package scheduler

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/nweber23/dbtote/internal/config"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestDaemon_StopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Daemon(ctx, []config.Schedule{{ID: "a", Target: "t", Cron: "0 0 1 1 *"}}, func(context.Context, config.Schedule) error { return nil }, quiet)
	}()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Daemon did not stop after cancel")
	}
}

func TestDaemon_RejectsBadCron(t *testing.T) {
	err := Daemon(context.Background(), []config.Schedule{{ID: "a", Cron: "nope"}}, nil, quiet)
	if err == nil {
		t.Error("expected error for invalid cron")
	}
}
