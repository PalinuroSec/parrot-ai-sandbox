package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	lockExclusive    = 2 // LOCKFILE_EXCLUSIVE_LOCK
	lockShared       = 0
	lockTryExclusive = lockExclusive | 1 // LOCKFILE_FAIL_IMMEDIATELY
	errLockBusy      = syscall.Errno(33) // ERROR_LOCK_VIOLATION
)

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

// Open the entry itself. Reject devices and all reparse points (including
// junctions), and validate the same handle that will be read or locked.
func openDiskFile(path string, access, disposition uint32) (*os.File, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	volume := filepath.VolumeName(abs)
	if len(volume) != 2 || volume[1] != ':' || !filepath.IsLocal(strings.TrimLeft(abs[len(volume):], `\`)) || strings.Contains(abs[len(volume):], ":") {
		return nil, fmt.Errorf("expected a local disk file: %s", path)
	}
	p, err := syscall.UTF16PtrFromString(abs)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, access, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, disposition, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	var info syscall.ByHandleFileInformation
	kind, err := syscall.GetFileType(h)
	if err == nil {
		err = syscall.GetFileInformationByHandle(h, &info)
	}
	if err != nil || kind != syscall.FILE_TYPE_DISK || info.FileAttributes&(syscall.FILE_ATTRIBUTE_REPARSE_POINT|syscall.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		syscall.CloseHandle(h)
		return nil, fmt.Errorf("expected a regular disk file: %s", path)
	}
	return os.NewFile(uintptr(h), abs), nil
}

func openInput(path string) (*os.File, error) {
	return openDiskFile(path, syscall.GENERIC_READ, syscall.OPEN_EXISTING)
}

func lockFile(path string, mode int) (*os.File, error) {
	f, err := openDiskFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, syscall.OPEN_ALWAYS)
	if err != nil {
		return nil, err
	}
	// Byte zero is written to update lease activity; lock a different byte.
	offset := syscall.Overlapped{Offset: 1}
	ok, _, err := lockFileEx.Call(f.Fd(), uintptr(mode), 0, 1, 0, uintptr(unsafe.Pointer(&offset)))
	if ok == 0 {
		f.Close()
		return nil, err
	}
	return f, nil
}

// NTFS does not implement Unix permission bits. Require an owner-controlled
// ACL. PowerShell is part of Windows; the path is data, never script text.
func privateDirectory(path string, _ os.FileInfo) bool {
	const check = `$ErrorActionPreference='Stop'
$item=Get-Item -Force -LiteralPath $env:PARROT_ACL_PATH
if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {exit 1}
$sid=[Security.Principal.SecurityIdentifier]
$me=[Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$acl=Get-Acl -LiteralPath $item.FullName
if ($acl.GetOwner($sid).Value -ne $me) {exit 1}
if (!$acl.GetSecurityDescriptorSddlForm('Access').Contains('D:') -or $acl.GetSecurityDescriptorSddlForm('Access').Contains('NO_ACCESS_CONTROL')) {exit 1}
foreach ($ace in $acl.GetAccessRules($true,$true,$sid)) {
  if ($ace.AccessControlType -eq 'Allow' -and $ace.IdentityReference.Value -notin @($me,'S-1-5-18','S-1-5-32-544','S-1-3-0')) {exit 1}
}
exit 0`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	program := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, program, "-NoProfile", "-NonInteractive", "-Command", check)
	cmd.Env = append(os.Environ(), "PARROT_ACL_PATH="+path)
	return cmd.Run() == nil
}

func safeWorkDir(path string, info os.FileInfo) bool { return privateDirectory(path, info) }

func configureReaper(cmd *exec.Cmd, _ *os.File) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | 0x8, HideWindow: true}
}

// Windows locks belong to the process, not an inherited descriptor. Acquire
// the lifetime lock after the launching transaction releases the project lock.
func claimWatch(ctx context.Context, dir, cid string) (func(), error) {
	lock, err := lockProject(dir, false)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	current, err := currentProject(ctx, dir)
	if err != nil {
		return nil, err
	}
	if current != cid {
		return nil, errors.New("workspace no longer current")
	}
	watch, err := lockFile(coordPath(dir, cid, "watch"), lockTryExclusive)
	if err != nil {
		return nil, err
	}
	return func() { watch.Close() }, nil
}
