package providerhooks

import "testing"

// ShutdownAll must invoke every registered provider's shutdown hook so no
// provider's browsers survive a signal-time sweep (M4).
func TestShutdownAllInvokesEveryRegisteredHook(t *testing.T) {
	mu.Lock()
	saved := registry
	registry = map[string]Hooks{}
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		registry = saved
		mu.Unlock()
	})

	called := map[string]int{}
	Register("alpha", Hooks{Shutdown: func(dir string) { called["alpha "+dir]++ }})
	Register("beta", Hooks{Shutdown: func(dir string) { called["beta "+dir]++ }})
	Register("no-shutdown-hook", Hooks{})

	ShutdownAll("/p")
	ShutdownAll("/p") // hooks are documented idempotent; calling twice must be safe

	if called["alpha /p"] != 2 || called["beta /p"] != 2 {
		t.Fatalf("expected both hooks called twice, got %v", called)
	}
}
