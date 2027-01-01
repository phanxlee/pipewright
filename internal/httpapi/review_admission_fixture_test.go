package httpapi

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/huangchengsir/pipewright/internal/maintenance"
	"github.com/huangchengsir/pipewright/internal/selfupdate"
)

func reviewAdmission(t *testing.T) (*selfupdate.Service, func(string) error) {
	t.Helper()
	st := testStoreAuth(t)
	dir := t.TempDir()
	exe := filepath.Join(dir, "exe")
	if e := os.WriteFile(exe, []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	s, e := selfupdate.New(st.DB, selfupdate.Options{Executable: exe, Directory: filepath.Join(dir, "work")})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	return s, func(id string) error { return maintenance.Fence(context.Background(), st.DB, id) }
}
