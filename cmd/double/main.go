package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Edgar-P-yan/double-subscription/internal/chain"
	"github.com/Edgar-P-yan/double-subscription/internal/logging"
	"github.com/Edgar-P-yan/double-subscription/internal/service"
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		log.Print(err.Error())
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "/etc/double/service.json", "private service configuration")
	exitPath := flag.String("exit", "/etc/double/netherlands.json", "private unchained Netherlands VLESS outbound")
	socksPath := flag.String("exit-socks", "", "optional private Netherlands SOCKS outbound")
	timewebPath := flag.String("exit-timeweb-socks", "", "optional private Timeweb SOCKS outbound")
	node := flag.String("node", "netherlands", "exit to use for offline -transform")
	transform := flag.Bool("transform", false, "transform stdin to a JSON subscription on stdout, without network access")
	check := flag.Bool("check", false, "validate configuration and exit without listening")
	showVersion := flag.Bool("version", false, "print build version")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	exits := make(map[string]chain.Exit)
	for _, spec := range []struct {
		node, path, name, protocol string
		tcpOnly                    bool
	}{
		{"netherlands", *exitPath, "Netherlands REALITY", "vless", false},
		{"netherlands-socks", *socksPath, "Netherlands SOCKS (TCP)", "socks", true},
		{"netherlands-timeweb-socks", *timewebPath, "Netherlands Timeweb SOCKS (TCP)", "socks", true},
	} {
		if spec.path == "" {
			continue
		}
		exitData, err := os.ReadFile(spec.path)
		if err != nil {
			return errors.New("could not read private exit configuration")
		}
		outbound, err := chain.ValidateExit(exitData)
		if err != nil {
			return err
		}
		if outbound["protocol"] != spec.protocol {
			return errors.New("exit protocol does not match selected route")
		}
		exits[spec.node] = chain.Exit{Outbound: outbound, Name: spec.name, TCPOnly: spec.tcpOnly}
	}
	if *transform {
		exit, ok := exits[*node]
		if !ok {
			return errors.New("offline exit is not configured")
		}
		data, err := io.ReadAll(io.LimitReader(os.Stdin, service.MaxInput+1))
		if err != nil || len(data) > service.MaxInput {
			return errors.New("could not read input within size limit")
		}
		out, _, err := chain.Transform(data, exit, false)
		if err != nil {
			return err
		}
		_, _ = os.Stdout.Write(append(out, '\n'))
		return nil
	}
	f, err := os.Open(*configPath)
	if err != nil {
		return errors.New("could not read private service configuration")
	}
	config, err := service.ReadConfig(f)
	f.Close()
	if err != nil {
		return err
	}
	if *check {
		fmt.Println("configuration valid")
		return nil
	}
	logger, closer, err := logging.New(config.Logging, os.Stdout)
	if err != nil {
		return err
	}
	defer func() {
		if closer.Close() != nil {
			log.Print("could not close structured log output")
		}
	}()
	logger = logger.With("version", version)
	handler := service.NewWithLogger(exits, logger)
	server := &http.Server{Addr: config.Listen, Handler: handler,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
		// The standard server logger may include sensitive request targets on
		// protocol failures. Use only our explicitly safe structured events.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	stopped := make(chan struct{})
	go func() {
		<-ctx.Done()
		logger.Info("shutdown_started")
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if server.Shutdown(shutdown) != nil {
			logger.Error("shutdown_timeout")
			_ = server.Close()
		}
		close(stopped)
	}()
	logger.Info("service_starting", "listen", config.Listen, "log_output", config.Logging.Output)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("listener_failed")
		stop()
		<-stopped
		return errors.New("HTTP listener failed")
	}
	<-stopped
	logger.Info("shutdown_complete")
	return nil
}
