package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/pprof"
	"strings"
	"time"
)

func normalizePprofLoopbackAddr(raw string) (string, error) {
	addr := strings.TrimSpace(raw)
	if addr == "" {
		return "", nil
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("invalid MYCODE_PPROF_ADDR %q: %w", raw, err)
	}
	if host == "" {
		host = "127.0.0.1"
	} else if !strings.EqualFold(host, "localhost") {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return "", fmt.Errorf("MYCODE_PPROF_ADDR must bind to loopback (got %q)", raw)
		}
	}
	return net.JoinHostPort(host, port), nil
}

func startOptionalPprofServer(rawAddr string) func() {
	_, stop, err := startPprofServer(rawAddr)
	if err != nil {
		log.Printf("pprof server disabled: %v", err)
		return nil
	}
	return stop
}

func startPprofServer(rawAddr string) (string, func(), error) {
	addr, err := normalizePprofLoopbackAddr(rawAddr)
	if err != nil || addr == "" {
		return "", nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	boundAddr := ln.Addr().String()
	log.Printf("pprof listening on http://%s/debug/pprof/", boundAddr)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("pprof server stopped: %v", err)
		}
	}()
	stop := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
	return boundAddr, stop, nil
}
