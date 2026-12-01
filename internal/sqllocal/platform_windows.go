//go:build windows

package sqllocal

import (
	"context"

	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type platform struct{}

func (platform) Instances() ([]string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Microsoft SQL Server\Instance Names\SQL`, registry.QUERY_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	return k.ReadValueNames(0)
}

func (platform) Services() ([]string, error) {
	m, err := mgr.Connect()
	if err != nil {
		return nil, err
	}
	defer m.Disconnect()
	names, err := m.ListServices()
	if err != nil {
		return nil, err
	}
	var running []string
	for _, n := range names {
		if n != "MSSQLSERVER" && (len(n) < 6 || n[:6] != "MSSQL$") {
			continue
		}
		s, err := m.OpenService(n)
		if err != nil {
			continue
		}
		st, err := s.Query()
		s.Close()
		if err == nil && st.State == svc.Running {
			running = append(running, n)
		}
	}
	return running, nil
}

func (platform) Listening(ctx context.Context) bool { return listening(ctx) }
