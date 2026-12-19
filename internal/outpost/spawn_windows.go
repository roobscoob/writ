package outpost

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procLogonUserW        = windows.NewLazySystemDLL("advapi32.dll").NewProc("LogonUserW")
	userenv               = windows.NewLazySystemDLL("userenv.dll")
	procLoadUserProfileW  = userenv.NewProc("LoadUserProfileW")
	procUnloadUserProfile = userenv.NewProc("UnloadUserProfile")
)

// profileInfo is PROFILEINFOW.
type profileInfo struct {
	Size        uint32
	Flags       uint32
	UserName    *uint16
	ProfilePath *uint16
	DefaultPath *uint16
	ServerName  *uint16
	PolicyPath  *uint16
	Profile     windows.Handle
}

const piNoUI = 1

// loadProfile loads (making, the first time) the user's profile and
// registry hive, and returns a function that unloads them.
func loadProfile(token windows.Token, user string) (func(), error) {
	name, err := windows.UTF16PtrFromString(user)
	if err != nil {
		return nil, err
	}
	info := profileInfo{Flags: piNoUI, UserName: name}
	info.Size = uint32(unsafe.Sizeof(info))
	if r, _, err := procLoadUserProfileW.Call(uintptr(token), uintptr(unsafe.Pointer(&info))); r == 0 {
		return nil, fmt.Errorf("loading %s's profile: %w", user, err)
	}
	return func() { procUnloadUserProfile.Call(uintptr(token), uintptr(info.Profile)) }, nil
}

const (
	logon32LogonInteractive = 2
	logon32ProviderDefault  = 0
)

func logonUser(user, password string) (windows.Token, error) {
	u, err := windows.UTF16PtrFromString(user)
	if err != nil {
		return 0, err
	}
	d, _ := windows.UTF16PtrFromString(".")
	p, err := windows.UTF16PtrFromString(password)
	if err != nil {
		return 0, err
	}
	var token windows.Token
	r, _, err := procLogonUserW.Call(
		uintptr(unsafe.Pointer(u)), uintptr(unsafe.Pointer(d)), uintptr(unsafe.Pointer(p)),
		logon32LogonInteractive, logon32ProviderDefault, uintptr(unsafe.Pointer(&token)))
	if r == 0 {
		return 0, fmt.Errorf("logging on %s: %w", user, err)
	}
	return token, nil
}

// writeScript puts command in a PowerShell script in dir, which the agent
// user can read but not write: what runs is what was recorded. It's run with
// -File because -EncodedCommand and -Command - turn PowerShell's error and
// progress output into CLIXML.
func writeScript(dir, command string) (string, error) {
	name := make([]byte, 12)
	if _, err := rand.Read(name); err != nil {
		return "", err
	}
	path := filepath.Join(dir, hex.EncodeToString(name)+".ps1")
	script := "\uFEFF" + // a BOM, or Windows PowerShell reads it as ANSI
		"[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)\r\n" +
		"$OutputEncoding = [Console]::OutputEncoding\r\n" +
		"$ProgressPreference = 'SilentlyContinue'\r\n" +
		command + "\r\n"
	return path, os.WriteFile(path, []byte(script), 0o644)
}

// newProc logs the agent user on with its password and runs command as it,
// in a job object so the whole tree can be killed.
func (o *Outpost) newProc(command string, env []string) (*proc, error) {
	password, err := os.ReadFile(o.cfg.PasswordFile)
	if err != nil {
		return nil, err
	}
	token, err := logonUser(o.cfg.User, strings.TrimSpace(string(password)))
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			token.Close()
		}
	}()
	unload, err := loadProfile(token, o.cfg.User)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !ok {
			unload()
		}
	}()
	userEnv, err := token.Environ(false)
	if err != nil {
		return nil, err
	}
	profile, err := token.GetUserProfileDirectory()
	if err != nil {
		return nil, err
	}

	script, err := writeScript(o.cfg.ScriptDir, command)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !ok {
			os.Remove(script)
		}
	}()
	cmd := exec.Command(`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
		"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
	cmd.Dir = profile
	cmd.Env = append(userEnv, env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Token:         syscall.Token(token),
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP,
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	ok = true
	return &proc{
		cmd: cmd,
		started: func() error {
			h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
			if err != nil {
				return err
			}
			defer windows.CloseHandle(h)
			return windows.AssignProcessToJobObject(job, h)
		},
		kill: func() {
			windows.TerminateJobObject(job, 1)
			if cmd.Process != nil {
				cmd.Process.Kill()
			}
		},
		cleanup: func() {
			windows.CloseHandle(job)
			unload()
			token.Close()
			os.Remove(script)
		},
	}, nil
}
