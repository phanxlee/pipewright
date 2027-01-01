package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/huangchengsir/pipewright/internal/auth"
)

func TestRequireGlobalAdminAllowsLegacyAdminAndInstanceAdmin(t *testing.T) {
	handler := requireGlobalAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	cases := []struct {
		name   string
		sess   *auth.Session
		status int
	}{
		{name: "legacy admin", sess: &auth.Session{Username: "admin", MultiTenant: false}, status: http.StatusNoContent},
		{name: "instance admin", sess: &auth.Session{Username: "admin", MultiTenant: true, InstanceAdmin: true}, status: http.StatusNoContent},
		{name: "employee", sess: &auth.Session{Username: "alice", MultiTenant: true, InstanceAdmin: false}, status: http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, "/settings/ai", nil).WithContext(context.WithValue(context.Background(), contextKeySession, tc.sess))
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("status=%d want=%d", w.Code, tc.status)
			}
		})
	}
}
