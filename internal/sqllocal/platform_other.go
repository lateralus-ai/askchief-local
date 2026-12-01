//go:build !windows

package sqllocal

import "context"

type platform struct{}

func (platform) Instances() ([]string, error)       { return nil, nil }
func (platform) Services() ([]string, error)        { return nil, nil }
func (platform) Listening(ctx context.Context) bool { return listening(ctx) }
