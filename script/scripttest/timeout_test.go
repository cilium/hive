package scripttest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cilium/hive/script"
)

func TestScriptTimeout(t *testing.T) {
	file := filepath.Join(t.TempDir(), "deadline.txt")
	if err := os.WriteFile(file, []byte("check-deadline\n"), 0600); err != nil {
		t.Fatal(err)
	}

	engine := func(check func(testing.TB, time.Time)) func(testing.TB, []string) *script.Engine {
		return func(t testing.TB, _ []string) *script.Engine {
			e := script.NewEngine()
			e.Cmds["check-deadline"] = script.Command(script.CmdUsage{}, func(s *script.State, _ ...string) (script.WaitFunc, error) {
				deadline, ok := s.Context().Deadline()
				if !ok {
					t.Error("script context has no deadline")
				} else {
					check(t, deadline)
				}
				return nil, nil
			})
			return e
		}
	}

	t.Run("parallel slot", func(t *testing.T) {
		if *breakFlag {
			t.Skip("scripts run sequentially in break mode")
		}
		timeout := time.Second
		if deadline, ok := t.Deadline(); ok {
			timeout = min(timeout, time.Until(deadline)/4)
		}
		var parentReturning time.Time
		Test(t, t.Context(), engine(func(t testing.TB, deadline time.Time) {
			// The parallel subtest cannot proceed until its parent returns.
			if want := parentReturning.Add(timeout); parentReturning.IsZero() || deadline.Before(want) {
				t.Errorf("deadline = %v, want no earlier than %v (timeout must start after the parent returns)", deadline, want)
			}
			if latest := time.Now().Add(timeout); deadline.After(latest) {
				t.Errorf("deadline = %v, want no later than %v", deadline, latest)
			}
		}), []string{}, file, WithScriptTimeout(timeout))
		parentReturning = time.Now()
	})

	t.Run("parent deadline", func(t *testing.T) {
		parentDeadline := time.Now().Add(10 * time.Second)
		ctx, cancel := context.WithDeadline(t.Context(), parentDeadline)
		defer cancel()
		Test(t, ctx, engine(func(t testing.TB, deadline time.Time) {
			if deadline.After(parentDeadline) {
				t.Errorf("deadline = %v, want no later than parent deadline %v", deadline, parentDeadline)
			}
		}), []string{}, file, NoParallel, WithScriptTimeout(time.Minute))
	})
}
