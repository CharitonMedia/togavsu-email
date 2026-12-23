package server

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/CharitonMedia/togavsu-email/internal/coreapi"
	"github.com/CharitonMedia/togavsu-email/internal/store"
)

// Only a person at the firm (attorney, staff or admin) files mail firm only. A client or
// accountant is refused before the core is called.
func TestFirmOnlyFilingRefusedOutsideTheFirm(t *testing.T) {
	s := &Server{}
	for _, roles := range [][]string{{"client"}, {"accountant"}, {"staff", "client"}} {
		v := Viewer{ViewerInfo: coreapi.ViewerInfo{UserID: "u1", Roles: roles}}
		_, err := s.FileAs(context.Background(), v, store.Message{}, "m1", "queue", true, false, nil)
		var he *httpError
		if !errors.As(err, &he) || he.status != http.StatusForbidden {
			t.Fatalf("%v filed firm only: %v", roles, err)
		}
	}
}
