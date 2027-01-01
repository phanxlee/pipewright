package selfupdate

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/huangchengsir/pipewright/internal/configstate"
	"github.com/huangchengsir/pipewright/internal/maintenance"
	"github.com/huangchengsir/pipewright/internal/store"
	"github.com/huangchengsir/pipewright/internal/storetest"
	"github.com/huangchengsir/pipewright/internal/version"
)

func TestPublicUpdateAllowsSupportedActiveDatabases(t *testing.T) {
	storetest.ForEachDialect(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		s := &Service{db: st.DB, ctx: ctx, instance: "policy-fixture", opts: Options{TotalTimeout: time.Second, Capabilities: func() (version.DeploymentMode, bool) { return version.ModeBinary, true }, Install: func(string, string) error { return nil }}}
		_, can := s.Capabilities()
		if !can {
			t.Fatal("ordinary database upgrade disabled")
		}
	})
}

func TestMigrationAdmissionRejectsPublicUpdateAndResume(t *testing.T) {
	h := fixture(t, func(_ *harness, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	ctx := context.Background()
	if e := maintenance.Drain(ctx, h.db, "migration"); e != nil {
		t.Fatal(e)
	}
	if _, e := h.s.Submit(ctx, Request{RequestID: "during-migration", Target: "2.0.0"}); !errors.Is(e, configstate.ErrMaintenance) {
		t.Fatal(e)
	}
	var n int
	if e := h.db.QueryRow("SELECT COUNT(*) FROM selfupdate_tasks").Scan(&n); e != nil || n != 0 {
		t.Fatal("migration admitted update", n, e)
	}
	if e := maintenance.Unfence(ctx, h.db, "migration"); e != nil {
		t.Fatal(e)
	}
	task, e := h.s.Submit(ctx, Request{RequestID: "before-migration", Target: "2.0.0"})
	if e != nil {
		t.Fatal(e)
	}
	wait(t, h.s, task.ID, "interrupted")
	if _, e = h.db.Exec("UPDATE selfupdate_control SET task_id=? WHERE id=1", "migration"); e != nil {
		t.Fatal(e)
	}
	if _, e = h.s.Resume(ctx, task.ID, "resume-during-migration"); !errors.Is(e, configstate.ErrMaintenance) {
		t.Fatal(e)
	}
	if h.installs.Load() != 0 {
		t.Fatal("fenced update installed")
	}
}

func TestMigrationAndUpdateAdmissionAreAtomic(t *testing.T) {
	h := fixture(t, func(_ *harness, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	start := make(chan struct{})
	drain := make(chan error, 1)
	submit := make(chan error, 1)
	go func() { <-start; drain <- maintenance.Drain(context.Background(), h.db, "migration") }()
	go func() {
		<-start
		_, e := h.s.Submit(context.Background(), Request{RequestID: "racing-update", Target: "2.0.0"})
		submit <- e
	}()
	close(start)
	a, b := <-drain, <-submit
	if a == nil && b == nil {
		t.Fatal("migration and update both admitted")
	}
	if a != nil && b != nil {
		t.Fatal("neither independent contender admitted", a, b)
	}
}
