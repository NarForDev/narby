package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

const (
	modifyRights      = 0x1301bf // icacls M
	readExecuteRights = 0x1200a9 // icacls RX
)

// grantEveryone adds an Everyone ACE with mask to path's DACL.
func grantEveryone(t *testing.T, path string, mask windows.ACCESS_MASK, inherit uint32) {
	t.Helper()
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: mask,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inherit,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(everyone),
		},
	}}, dacl)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestStateDirWritableByOthersIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "narby")
	if err := ensureStateDir(dir); err != nil {
		t.Fatalf("fresh state dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "narby.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	grantEveryone(t, dir, modifyRights, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	err := checkStateDir(dir)
	if err == nil || !strings.Contains(err.Error(), "Everyone") {
		t.Fatalf("check = %v, want a refusal naming Everyone", err)
	}
	if err := ensureStateDir(dir); err == nil {
		t.Fatal("ensureStateDir accepted an existing writable dir with files in it")
	}
	// Clients refuse it too, before connecting.
	if _, err := Dial(context.Background(), dir); err == nil || !strings.Contains(err.Error(), "Everyone") {
		t.Fatalf("dial = %v, want a refusal", err)
	}
	if _, err := Connect(context.Background(), dir, "v", func() error { t.Fatal("launched"); return nil }); err == nil {
		t.Fatal("connect accepted a writable dir")
	}
}

func TestStateDirReadOnlyGrantIsAllowed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "narby")
	if err := ensureStateDir(dir); err != nil {
		t.Fatal(err)
	}
	grantEveryone(t, dir, readExecuteRights, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	if err := checkStateDir(dir); err != nil {
		t.Fatalf("read-only grant refused: %v", err)
	}
}

// TestNewStateDirUnderWritableParentIsMadePrivate: a state dir Narby creates
// where the parent lets everyone write (as D:\ does) does not inherit that.
func TestNewStateDirUnderWritableParentIsMadePrivate(t *testing.T) {
	parent := t.TempDir()
	grantEveryone(t, parent, modifyRights, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	dir := filepath.Join(parent, "narby")
	if err := checkStateDir(dir); err != nil {
		t.Fatalf("a missing dir should pass: %v", err)
	}
	if err := ensureStateDir(dir); err != nil {
		t.Fatalf("ensureStateDir: %v", err)
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if s := sd.String(); strings.Contains(s, ";;;WD)") {
		t.Fatalf("new state dir still grants Everyone: %s", s)
	}
}

func TestSocketIsPrivate(t *testing.T) {
	dir := stateDir(t)
	grantEveryone(t, dir, readExecuteRights, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	startServing(t, dir)
	sd, err := windows.GetNamedSecurityInfo(socketPath(dir), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if s := sd.String(); !strings.HasPrefix(s, "D:P") || strings.Contains(s, ";;;WD)") {
		t.Fatalf("socket DACL = %s, want protected and without Everyone", s)
	}
}

// TestEmptyStateDirIsMadePrivate: an existing empty directory, such as one
// the user made for NARBY_STATE_DIR, holds nothing planted and is fixed.
func TestEmptyStateDirIsMadePrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "narby")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	grantEveryone(t, dir, modifyRights, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	if err := ensureStateDir(dir); err != nil {
		t.Fatalf("ensureStateDir: %v", err)
	}
}
