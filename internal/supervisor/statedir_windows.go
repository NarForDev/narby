package supervisor

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fileDeleteChild              = 0x40 // FILE_DELETE_CHILD
	accessAllowedCallbackACEType = 9    // ACCESS_ALLOWED_CALLBACK_ACE_TYPE
)

// writeRights let a principal add, replace or delete files in the state
// directory, or take it over.
const writeRights = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | fileDeleteChild |
	windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_WRITE | windows.GENERIC_ALL

// checkStateDir refuses a state directory owned by, or writable by, anyone
// but the current user, SYSTEM and Administrators. Read-only grants to
// others are allowed. A directory that does not exist passes.
func checkStateDir(dir string) error {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the permissions of state directory %s: %w", dir, err)
	}
	user, err := currentUser()
	if err != nil {
		return err
	}
	trusted := func(sid *windows.SID) bool {
		return sid.Equals(user) || sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("read the owner of state directory %s: %w", dir, err)
	}
	if !trusted(owner) {
		return fmt.Errorf("state directory %s is owned by %s, not by you, so its owner can control the supervisor; take ownership of it (takeown /f \"%s\") or set NARBY_STATE_DIR to a private directory",
			dir, accountName(owner), dir)
	}
	dacl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && dacl == nil {
		return fmt.Errorf("state directory %s has no access control list (is it on a FAT or exFAT drive?), so every user can control the supervisor; set NARBY_STATE_DIR to a private directory on an NTFS drive", dir)
	}
	if err != nil {
		return fmt.Errorf("read the permissions of state directory %s: %w", dir, err)
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("read the permissions of state directory %s: %w", dir, err)
		}
		// Callback ACEs have the same layout. Deny ACEs only take access away.
		if t := ace.Header.AceType; t != windows.ACCESS_ALLOWED_ACE_TYPE && t != accessAllowedCallbackACEType || ace.Mask&writeRights == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		// CREATOR OWNER stands for whoever creates a file, who could already write.
		if trusted(sid) || sid.IsWellKnown(windows.WinCreatorOwnerSid) {
			continue
		}
		name := accountName(sid)
		return fmt.Errorf("state directory %s lets %s write to it (access mask %#x), so that principal can control the supervisor; remove the access (icacls \"%s\" /inheritance:d, then icacls \"%s\" /remove:g \"%s\") or set NARBY_STATE_DIR to a private directory",
			dir, name, uint32(ace.Mask), dir, dir, name)
	}
	return nil
}

// restrictNewStateDir gives a state directory Narby just created a protected
// DACL for the current user, SYSTEM and Administrators only, but only when
// the permissions it inherited fail checkStateDir: benign inherited grants,
// such as read access for an agent's sandbox users, are kept.
func restrictNewStateDir(dir string) error {
	if checkStateDir(dir) == nil {
		return nil
	}
	return setPrivateDACL(dir, "OICI")
}

// restrictSocket limits the socket file to the current user, SYSTEM and
// Administrators, whatever it inherited from the state directory.
func restrictSocket(path string) error { return setPrivateDACL(path, "") }

func setPrivateDACL(path, inherit string) error {
	user, err := currentUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;%[1]s;FA;;;%[2]s)(A;%[1]s;FA;;;SY)(A;%[1]s;FA;;;BA)", inherit, user))
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("restrict the permissions of %s: %w", path, err)
	}
	return nil
}

func currentUser() (*windows.SID, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("identify the current user: %w", err)
	}
	return tu.User.Sid, nil
}

// accountName is sid's DOMAIN\name, or its *S-1-... form (as icacls takes
// it) when it names no account.
func accountName(sid *windows.SID) string {
	account, domain, _, err := sid.LookupAccount("")
	switch {
	case err != nil:
		return "*" + sid.String()
	case domain != "":
		return domain + `\` + account
	}
	return account
}
