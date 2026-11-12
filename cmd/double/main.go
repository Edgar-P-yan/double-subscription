package main

import (
	"context"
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
	"github.com/Edgar-P-yan/double-subscription/internal/service"
)

var version = "dev"

func main() {
	configPath := flag.String("config", "/etc/double/service.json", "private service configuration")
	exitPath := flag.String("exit", "/etc/double/netherlands.json", "private unchained Netherlands VLESS outbound")
	socksPath := flag.String("exit-socks", "", "optional private Netherlands SOCKS outbound")
	timewebPath := flag.String("exit-timeweb-socks", "", "optional private Timeweb SOCKS outbound")
	node := flag.String("node", "netherlands", "exit to use for offline -transform")
	hashSource := flag.Bool("hash-source", false, "read one subscription URL from stdin and print its allowlist digest")
	transform := flag.Bool("transform", false, "transform stdin to a JSON subscription on stdout, without network access")
	check := flag.Bool("check", false, "validate configuration and exit without listening")
	showVersion := flag.Bool("version", false, "print build version")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if *hashSource {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 16385))
		if err != nil {
			log.Fatal("could not read subscription URL")
		}
		for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
			b = b[:len(b)-1]
		}
		_, u, err := service.ParseSource("/netherlands/" + string(b))
		if err != nil {
			log.Fatal("invalid subscription URL")
		}
		fmt.Println(service.SourceHash(u))
		return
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
			log.Fatal("could not read private exit configuration")
		}
		outbound, err := chain.ValidateExit(exitData)
		if err != nil {
			log.Fatal(err.Error())
		}
		if outbound["protocol"] != spec.protocol {
			log.Fatal("exit protocol does not match selected route")
		}
		exits[spec.node] = chain.Exit{Outbound: outbound, Name: spec.name, TCPOnly: spec.tcpOnly}
	}
	if *transform {
		exit, ok := exits[*node]
		if !ok {
			log.Fatal("offline exit is not configured")
		}
		data, err := io.ReadAll(io.LimitReader(os.Stdin, service.MaxInput+1))
		if err != nil || len(data) > service.MaxInput {
			log.Fatal("could not read input within size limit")
		}
		out, _, err := chain.Transform(data, exit, false)
		if err != nil {
			log.Fatal(err.Error())
		}
		_, _ = os.Stdout.Write(append(out, '\n'))
		return
	}
	f, err := os.Open(*configPath)
	if err != nil {
		log.Fatal("could not read private service configuration")
	}
	config, err := service.ReadConfig(f)
	f.Close()
	if err != nil {
		log.Fatal(err.Error())
	}
	if *check {
		fmt.Println("configuration valid")
		return
	}
	handler := service.New(config, exits)
	server := &http.Server{Addr: config.Listen, Handler: handler,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
		// The standard server logger may include sensitive request targets on
		// protocol failures. Handler errors are static and never log requests.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("double %s starting on loopback; request logging disabled", version)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal("HTTP listener failed")
	}
}
