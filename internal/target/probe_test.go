package target

import (
	"context"
	"net"
	"testing"

	"github.com/huangchengsir/pipewright/internal/vault"
)

func TestProbePortOpenAndClosed(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	db := testDB(t)
	v := vault.New(db, testMasterKey())
	credID := newSSHCred(t, v, "secret-pw")
	upSvc := New(db, v, &capturingDialer{})
	openSrv, err := upSvc.Create(context.Background(), CreateInput{Name: "open", Host: "127.0.0.1", Port: port, User: "u", CredentialID: credID})
	if err != nil {
		t.Fatal(err)
	}
	res, err := upSvc.Probe(context.Background(), openSrv.ID)
	if err != nil || res == nil || !res.OK || res.Err != "" {
		t.Fatalf("open probe = %+v, %v", res, err)
	}
	_ = ln.Close()

	// Closed port: allocate then close a listener to obtain a currently unused port.
	closedLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closedLn.Addr().(*net.TCPAddr).Port
	_ = closedLn.Close()
	downSvc := New(db, v, &capturingDialer{})
	closedSrv, err := downSvc.Create(context.Background(), CreateInput{Name: "closed", Host: "127.0.0.1", Port: closedPort, User: "u", CredentialID: credID})
	if err != nil {
		t.Fatal(err)
	}
	res, err = downSvc.Probe(context.Background(), closedSrv.ID)
	if err != nil || res == nil || res.OK || res.Err == "" {
		t.Fatalf("closed probe = %+v, %v", res, err)
	}
}
