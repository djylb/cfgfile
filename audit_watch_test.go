package cfgfile_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/djylb/cfgfile"
	"github.com/djylb/timeshim"
)

func TestAuditWatchDebouncesEveryObservedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type config struct {
			Value int `json:"value"`
		}
		path := filepath.Join(t.TempDir(), "watch.json")
		put := func(data string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		put(`{"value":0}`)
		f, err := cfgfile.Open[config](path, nil)
		if err != nil {
			t.Fatal(err)
		}
		clock := timeshim.NewFake(time.Now())
		changes := make(chan int, 4)
		w, err := f.Watch(context.Background(), cfgfile.WatchOptions[config]{
			Interval: time.Second, Debounce: 3 * time.Second, Clock: clock,
			OnChange: func(c cfgfile.Change[config]) { changes <- c.New.Value },
			OnError:  func(err error) { t.Error(err) },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { w.Close(); <-w.Done() }()
		synctest.Wait()

		put(`{"value":1}`)
		clock.Advance(time.Second)
		synctest.Wait()     // first edit is observed at t=1, deadline t=4
		put(`{"value":22}`) // different length, independent of filesystem timestamp resolution
		clock.Advance(time.Second)
		synctest.Wait() // second edit is observed at t=2, deadline must become t=5
		clock.Advance(2 * time.Second)
		synctest.Wait()
		select {
		case value := <-changes:
			t.Fatalf("reload before three quiet seconds: value=%d", value)
		default:
		}
		clock.Advance(time.Second)
		synctest.Wait()
		select {
		case value := <-changes:
			if value != 22 {
				t.Fatalf("reload value=%d, want 22", value)
			}
		default:
			t.Fatal("no reload after the quiet period")
		}
	})
}

func TestWatchRemovalBeforeStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := write(t, v2)
		f, err := cfgfile.Open[Config](path, opts())
		if err != nil {
			t.Fatal(err)
		}
		if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
		clock := timeshim.NewFake(time.Now())
		var got error
		w, err := f.Watch(t.Context(), cfgfile.WatchOptions[Config]{
			Clock: clock, Interval: time.Second, Debounce: time.Millisecond,
			OnError: func(err error) { got = err },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { w.Close(); <-w.Done() }()
		synctest.Wait()
		clock.Advance(time.Second)
		synctest.Wait()
		clock.Advance(time.Millisecond)
		synctest.Wait()
		if !errors.Is(got, cfgfile.ErrRemoved) {
			t.Fatalf("removal: %v", got)
		}
	})
}
