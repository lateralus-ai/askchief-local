//go:build windows

package winsvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"
)

// IsService reports whether the process was started by the Windows service
// manager.
func IsService() bool {
	ok, err := svc.IsWindowsService()
	return err == nil && ok
}

// Install registers the service (or updates it when it exists): the bridge
// at exe with its configuration file, started automatically (delayed, so the
// network is up), restarted on failure, running as NT SERVICE\askchief-bridge.
// It also registers the service as an Event Log source.
// restart is the wait before each restart after a failure (0: 10, 30, then
// 60 seconds).
func Install(exe, configPath string, restart time.Duration) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connecting to the service manager (run as an administrator): %w", err)
	}
	defer m.Disconnect()
	want := mgr.Config{
		DisplayName:      "Ask Chief bridge",
		Description:      "Connects this server's chosen databases to Ask Chief through one outbound connection. https://github.com/lateralus-ai/askchief-local",
		StartType:        mgr.StartAutomatic,
		DelayedAutoStart: true,
		ServiceStartName: Account,
		// A virtual account needs the service's own SID.
		SidType: windows.SERVICE_SID_TYPE_UNRESTRICTED,
	}
	s, err := m.OpenService(Name)
	if err == nil {
		cur, err := s.Config()
		if err != nil {
			s.Close()
			return err
		}
		want.ServiceType = cur.ServiceType
		want.ErrorControl = cur.ErrorControl
		want.BinaryPathName = commandLine(exe, "-config", configPath)
		if err := s.UpdateConfig(want); err != nil {
			s.Close()
			return fmt.Errorf("updating the service: %w", err)
		}
	} else {
		s, err = m.CreateService(Name, exe, want, "-config", configPath)
		if err != nil {
			return fmt.Errorf("creating the service: %w", err)
		}
	}
	defer s.Close()
	delays := []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second}
	if restart > 0 {
		delays = []time.Duration{restart, restart, restart}
	}
	var actions []mgr.RecoveryAction
	for _, d := range delays {
		actions = append(actions, mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: d})
	}
	if err := s.SetRecoveryActions(actions, uint32((24 * time.Hour).Seconds())); err != nil {
		return fmt.Errorf("setting the restart on failure: %w", err)
	}
	// Exiting with an error (not only crashing) counts as a failure.
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	if err := eventlog.InstallAsEventCreate(Name, eventlog.Error|eventlog.Warning|eventlog.Info); err != nil &&
		!strings.Contains(err.Error(), "exists") {
		return fmt.Errorf("registering the Event Log source: %w", err)
	}
	return nil
}

func commandLine(exe string, args ...string) string {
	parts := []string{syscall.EscapeArg(exe)}
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	return strings.Join(parts, " ")
}

// Uninstall stops and removes the service and its Event Log source.
func Uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connecting to the service manager (run as an administrator): %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(Name)
	if err != nil {
		return nil // not installed
	}
	defer s.Close()
	stop(s) //nolint:errcheck // removed anyway
	if err := s.Delete(); err != nil {
		return fmt.Errorf("removing the service: %w", err)
	}
	eventlog.Remove(Name) //nolint:errcheck // may never have been registered
	return nil
}

// Start starts the service.
func Start() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(Name)
	if err != nil {
		return fmt.Errorf("the service is not installed: %w", err)
	}
	defer s.Close()
	if st, err := s.Query(); err == nil && st.State == svc.Running {
		return nil
	}
	return s.Start()
}

// Stop stops the service and waits for it to stop.
func Stop() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(Name)
	if err != nil {
		return nil
	}
	defer s.Close()
	return stop(s)
}

func stop(s *mgr.Service) error {
	st, err := s.Query()
	if err != nil {
		return err
	}
	if st.State == svc.Stopped {
		return nil
	}
	if st.State != svc.StopPending {
		if _, err := s.Control(svc.Stop); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		if st, err = s.Query(); err != nil {
			return err
		}
		if st.State == svc.Stopped {
			return nil
		}
	}
	return errors.New("the service did not stop within 30 s")
}

// Run runs fn as the service until the service manager stops it. Logs go to
// the file beside configPath and to the Event Log (information and above).
func Run(fn func(ctx context.Context, log *slog.Logger) error, configPath string) error {
	file, err := OpenLog(LogPath(configPath))
	if err != nil {
		return err
	}
	defer file.Close()
	el, err := eventlog.Open(Name)
	if err != nil {
		el = nil // not registered: the file alone
	} else {
		defer el.Close()
	}
	log := slog.New(slog.NewTextHandler(&tee{file: file, el: el}, nil))
	return svc.Run(Name, &handler{fn: fn, log: log})
}

type handler struct {
	fn  func(ctx context.Context, log *slog.Logger) error
	log *slog.Logger
}

func (h *handler) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.fn(ctx, h.log) }()
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				h.log.Error("stopped", "err", err)
				return true, 1 // a failure: the service manager restarts it
			}
			return false, 0
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				st <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				st <- svc.Status{State: svc.StopPending, WaitHint: 20000}
				cancel()
				select {
				case <-done:
				case <-time.After(20 * time.Second):
				}
				h.log.Info("stopped by the service manager")
				return false, 0
			}
		}
	}
}

// tee writes each log line to the file, and information and above to the
// Event Log (slog's text handler writes one record per call).
type tee struct {
	file *RotatingFile
	el   *eventlog.Log
}

func (t *tee) Write(p []byte) (int, error) {
	n, err := t.file.Write(p)
	if t.el != nil {
		msg := string(bytes.TrimRight(p, "\n"))
		switch {
		case strings.Contains(msg, " level=ERROR "):
			t.el.Error(3, msg) //nolint:errcheck
		case strings.Contains(msg, " level=WARN "):
			t.el.Warning(2, msg) //nolint:errcheck
		case strings.Contains(msg, " level=INFO "):
			t.el.Info(1, msg) //nolint:errcheck
		}
	}
	return n, err
}

// State is the service's state: "" when it is not installed, else
// "running", "stopped" or "pending". It asks only for the rights to connect
// to the service manager and to query the service's status, which every
// user has: an ordinary (not elevated) window sees an installed service.
func State() (string, error) {
	h, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "", fmt.Errorf("connecting to the service manager: %w", err)
	}
	defer windows.CloseServiceHandle(h)
	name, err := windows.UTF16PtrFromString(Name)
	if err != nil {
		return "", err
	}
	sh, err := windows.OpenService(h, name, windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("looking at the service: %w", err)
	}
	s := &mgr.Service{Name: Name, Handle: sh}
	defer s.Close()
	st, err := s.Query()
	if err != nil {
		return "", err
	}
	switch st.State {
	case svc.Running:
		return "running", nil
	case svc.Stopped:
		return "stopped", nil
	default:
		return "pending", nil
	}
}
