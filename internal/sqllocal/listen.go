package sqllocal

import (
	"context"
	"net"
	"time"
)

func listening(ctx context.Context) bool {
	d := net.Dialer{Timeout: 400 * time.Millisecond}
	c, err := d.DialContext(ctx, "tcp", "127.0.0.1:1433")
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
