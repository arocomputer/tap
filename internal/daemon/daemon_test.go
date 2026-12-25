package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestEndsWhenUnused pins that a daemon nobody uses goes away by itself, and that a second one
// for the same config leaves at once.
func TestEndsWhenUnused(t *testing.T) {
	run, err := os.MkdirTemp("/tmp", "tap-run-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(run)
	t.Setenv("XDG_RUNTIME_DIR", run)
	defer func(was time.Duration) { linger = was }(linger)
	linger = 500 * time.Millisecond
	path := filepath.Join(t.TempDir(), "servers.json")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first := make(chan error, 1)
	go func() { first <- Run(ctx, path, "test", nil) }()
	for ctx.Err() == nil {
		if info, _ := Status(ctx, path, "test"); info != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := Run(ctx, path, "test", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-first:
		t.Fatal("the first daemon left with the second")
	default:
	}
	if err := <-first; err != nil || ctx.Err() != nil {
		t.Fatal(err, ctx.Err())
	}
}
