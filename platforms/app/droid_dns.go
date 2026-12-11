//go:build vauthandroid

package main

import (
	"context"
	"net"
	"time"
)

// dnsServers — у программы, собранной под linux, на Android нет /etc/resolv.conf, а системный
// резолвер (netd) без cgo недоступен: имена спрашиваем у публичных DNS напрямую.
var dnsServers = []string{"8.8.8.8:53", "1.1.1.1:53", "77.88.8.8:53", "9.9.9.9:53"}

// useDNS — резолвер Go по TCP: соединение не установилось — следующий сервер (по UDP отказ
// узнался бы только по таймауту). Резолвер Go сам говорит по TCP, если соединение не пакетное.
func useDNS() {
	d := net.Dialer{Timeout: 3 * time.Second}
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var last error
			for _, s := range dnsServers {
				c, err := d.DialContext(ctx, "tcp", s)
				if err == nil {
					return c, nil
				}
				last = err
			}
			return nil, last
		},
	}
}
