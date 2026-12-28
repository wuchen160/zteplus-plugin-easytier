// Package applet implements the EasyTier controller, supervisor and native
// ZTEPlus Web UI. It only depends on the Go standard library.
package applet

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed web/*
var embeddedWeb embed.FS

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func defaultAdminPort() string {
	v := strings.TrimSpace(os.Getenv("RPKG_ADMIN_PORT"))
	if p, err := strconv.Atoi(v); err == nil && p >= 1 && p <= 65535 {
		return strconv.Itoa(p)
	}
	return DefaultAdminPort
}

func defaultListenAddr() string {
	return "127.0.0.1:" + defaultAdminPort()
}

func runStatusCLI(listen string) error {
	client := &http.Client{
		Timeout:   8 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	resp, err := client.Get("http://" + listen + "/api/status")
	if err != nil {
		return fmt.Errorf("无法连接插件服务（%s）：%w", listen, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("状态接口返回 HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var st StatusResponse
	if err := json.Unmarshal(body, &st); err != nil {
		return fmt.Errorf("解析状态响应失败：%w", err)
	}
	fmt.Println(formatStatusSummary(st))
	return nil
}

func formatStatusSummary(st StatusResponse) string {
	var b strings.Builder
	if st.Running {
		fmt.Fprintf(&b, "状态：运行中（pid %d）\n", st.PID)
	} else {
		b.WriteString("状态：已停止\n")
	}
	if st.Settings.IPv4 != "" {
		fmt.Fprintf(&b, "虚拟 IP：%s\n", st.Settings.IPv4)
	}
	if st.Settings.NetworkName != "" {
		fmt.Fprintf(&b, "网络：%s\n", st.Settings.NetworkName)
	}
	coreState := "缺失"
	if st.CorePresent {
		coreState = "已内置"
	}
	version := st.CoreVersion
	if version == "" {
		version = "版本未知"
	}
	fmt.Fprintf(&b, "核心：%s（%s）\n", coreState, version)
	if st.TUNPresent {
		fmt.Fprintf(&b, "TUN：%s 已创建\n", st.DevName)
	} else {
		fmt.Fprintf(&b, "TUN：%s 未创建\n", st.DevName)
	}
	if st.Restarts > 0 {
		fmt.Fprintf(&b, "重启次数：%d\n", st.Restarts)
	}
	if st.LastError != "" {
		fmt.Fprintf(&b, "最近异常：%s\n", st.LastError)
	}
	return strings.TrimRight(b.String(), "\n")
}

// Main runs the easytier-ui applet with a local FlagSet so it composes cleanly in zteplus-box.
func Main() {
	defaultDataDir := envOr("RPKG_DATA_DIR", ".")
	defaultRuntimeDir := envOr("RPKG_RUNTIME_DIR", "/tmp/zteplus-easytier")
	defaultLANIP := envOr("RPKG_LAN_IP", "192.168.5.1")
	defaultLANBridge := envOr("RPKG_LAN_BRIDGE", "br0")
	defaultCore := envOr("EASYTIER_CORE_BIN", filepath.Join(envOr("RPKG_PKG_DIR", "."), "bin", "easytier-core"))

	flags := flag.NewFlagSet("easytier-ui", flag.ContinueOnError)
	listen := flags.String("listen", defaultListenAddr(), "HTTP listen address")
	dataDir := flags.String("data-dir", defaultDataDir, "persistent data directory (RPKG_DATA_DIR)")
	runtimeDir := flags.String("runtime-dir", defaultRuntimeDir, "RAM tmpfs runtime directory (RPKG_RUNTIME_DIR)")
	lanIP := flags.String("lan-ip", defaultLANIP, "router LAN IPv4 address (RPKG_LAN_IP)")
	lanBridge := flags.String("lan-bridge", defaultLANBridge, "router LAN bridge name (RPKG_LAN_BRIDGE)")
	coreBin := flags.String("core-bin", defaultCore, "path to easytier-core binary")
	statusMode := flags.Bool("status", false, "query running service status and exit")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}

	if *statusMode {
		if err := runStatusCLI(*listen); err != nil {
			fmt.Fprintf(os.Stderr, "easytier: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if err := os.MkdirAll(*runtimeDir, 0700); err != nil {
		log.Fatalf("easytier: init runtime dir: %v", err)
	}
	store, err := NewStore(*dataDir, *lanIP)
	if err != nil {
		log.Fatalf("easytier: init settings: %v", err)
	}
	supervisor := NewSupervisor(*coreBin, *runtimeDir, store)
	supervisor.Start()

	webSub, err := fs.Sub(embeddedWeb, "web")
	if err != nil {
		log.Fatalf("easytier: embed web: %v", err)
	}
	app := NewAppServer(store, supervisor, webSub, *lanIP, *lanBridge)

	srv := &http.Server{
		Addr:              *listen,
		Handler:           app,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      25 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigCh)

	errCh := make(chan error, 1)
	go func() {
		log.Printf("easytier-ui listening on %s (lan_cidr=%s, runtime=%s, core=%s)", *listen, store.LANCIDR(), *runtimeDir, *coreBin)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case sig := <-sigCh:
		log.Printf("easytier-ui received signal %v, shutting down", sig)
		supervisor.Stop()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	case err := <-errCh:
		supervisor.Stop()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("easytier-ui server error: %v", err)
		}
	}
}
