package config

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"strconv"
)

type Config struct {
	HTTPAddr string
}

func Load() (Config, error) {
	addr := os.Getenv("AF_HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return Config{}, errors.New("AF_HTTP_ADDR must be in host:port format")
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return Config{}, errors.New("AF_HTTP_ADDR must use a loopback address")
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return Config{}, errors.New("AF_HTTP_ADDR port must be between 0 and 65535")
	}
	return Config{HTTPAddr: net.JoinHostPort(ip.String(), strconv.FormatUint(number, 10))}, nil
}
