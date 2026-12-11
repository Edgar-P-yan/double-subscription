package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Edgar-P-yan/double-subscription/internal/chain"
	"github.com/Edgar-P-yan/double-subscription/internal/logging"
	"github.com/Edgar-P-yan/double-subscription/internal/service"
)

var version = "dev"

var exitSlug = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

type exitSpec struct {
	Slug     string          `json:"slug"`
	Name     string          `json:"name"`
	File     string          `json:"file,omitempty"`
	Outbound json.RawMessage `json:"outbound,omitempty"`
}

// readExitSpecs keeps paths and credentials out of errors and accepts no
// unrecognized fields that could give an operator a false sense of protection.
func readExitSpecs(path string) ([]exitSpec, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("could not read private exits manifest")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() > 65536 {
		return nil, errors.New("invalid exits manifest")
	}
	var document struct {
		Exits []exitSpec `json:"exits"`
	}
	d := json.NewDecoder(io.LimitReader(f, 65537))
	d.DisallowUnknownFields()
	if d.Decode(&document) != nil {
		return nil, errors.New("invalid exits manifest")
	}
	var extra any
	if d.Decode(&extra) != io.EOF || document.Exits == nil || len(document.Exits) > 32 {
		return nil, errors.New("invalid exits manifest")
	}
	seen := make(map[string]bool)
	for _, spec := range document.Exits {
		fromFile := spec.File != "" && strings.HasPrefix(spec.File, "/") && len(spec.Outbound) == 0
		inline := spec.File == "" && len(spec.Outbound) > 0
		if !exitSlug.MatchString(spec.Slug) || seen[spec.Slug] || !validExitName(spec.Name) || (!fromFile && !inline) {
			return nil, errors.New("invalid exits manifest")
		}
		seen[spec.Slug] = true
	}
	return document.Exits, nil
}

func validExitName(name string) bool {
	if name == "" || len(name) > 256 || !utf8.ValidString(name) || strings.TrimSpace(name) != name {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func loadExit(path, name string) (chain.Exit, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return chain.Exit{}, errors.New("could not read private exit configuration")
	}
	return loadExitData(data, name)
}

func loadExitData(data []byte, name string) (chain.Exit, error) {
	outbound, err := chain.ValidateExit(data)
	if err != nil {
		return chain.Exit{}, err
	}
	return chain.Exit{Outbound: outbound, Name: name, TCPOnly: outbound["protocol"] == "socks"}, nil
}

func loadExitSpec(spec exitSpec) (chain.Exit, error) {
	if spec.File != "" {
		return loadExit(spec.File, spec.Name)
	}
	return loadExitData(spec.Outbound, spec.Name)
}

func main() {
	if err := run(); err != nil {
		log.Print(err.Error())
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "/etc/double/service.json", "private service configuration")
	exitPath := flag.String("exit", "", "optional legacy Netherlands VLESS outbound")
	socksPath := flag.String("exit-socks", "", "optional private Netherlands SOCKS outbound")
	timewebPath := flag.String("exit-timeweb-socks", "", "optional private Timeweb SOCKS outbound")
	exitsPath := flag.String("exits", "", "private manifest of named exit outbounds")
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
	if *exitsPath != "" {
		specs, err := readExitSpecs(*exitsPath)
		if err != nil {
			return err
		}
		for _, spec := range specs {
			exit, err := loadExitSpec(spec)
			if err != nil {
				return err
			}
			exits[spec.Slug] = exit
		}
	}
	for _, spec := range []struct {
		node, path, name, protocol string
	}{
		{"netherlands", *exitPath, "Netherlands REALITY", "vless"},
		{"netherlands-socks", *socksPath, "Netherlands SOCKS (TCP)", "socks"},
		{"netherlands-timeweb-socks", *timewebPath, "Netherlands Timeweb SOCKS (TCP)", "socks"},
	} {
		if spec.path == "" {
			continue
		}
		if _, exists := exits[spec.node]; exists {
			return errors.New("duplicate exit slug")
		}
		exit, err := loadExit(spec.path, spec.name)
		if err != nil {
			return err
		}
		if exit.Outbound["protocol"] != spec.protocol {
			return errors.New("exit protocol does not match selected route")
		}
		exits[spec.node] = exit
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
