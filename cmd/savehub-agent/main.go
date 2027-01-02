package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"savehub/internal/agent"
)

func defaultConfigPath() string {
	home, _ := os.UserHomeDir()
	if home == "" {
		home = "/home/deck"
	}
	return filepath.Join(home, ".config", "savehub-agent", "config.yaml")
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	if len(os.Args) < 2 {
		runDaemon(nil)
		return
	}

	switch os.Args[1] {
	case "run":
		runDaemon(os.Args[2:])
	case "pre-launch":
		runPreLaunch(os.Args[2:])
	case "sync-once":
		runSyncOnce(os.Args[2:])
	case "status":
		runStatus(os.Args[2:])
	case "self-update":
		runSelfUpdate(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Printf("savehub-agent %s\n", agent.AgentVersion)
	default:
		// If flags were passed directly without a subcommand, default to `run`.
		if len(os.Args[1]) > 0 && os.Args[1][0] == '-' {
			runDaemon(os.Args[1:])
			return
		}
		printUsage()
		os.Exit(2)
	}
}

func runDaemon(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfigPath(), "Path to agent config.yaml")
	_ = fs.Parse(args)

	cfg, err := agent.LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("load config %s failed: %v", *cfgPath, err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ag := agent.New(cfg)
	if err := ag.Run(ctx); err != nil {
		if errors.Is(err, agent.ErrRestartForUpdate) {
			log.Printf("savehub-agent updated successfully; exiting cleanly for systemd restart")
			return
		}
		log.Fatalf("agent exited with error: %v", err)
	}
}

func runPreLaunch(args []string) {
	fs := flag.NewFlagSet("pre-launch", flag.ExitOnError)
	sockPath := fs.String("socket", "/tmp/savehub-agent.sock", "Agent local IPC socket path")
	timeout := fs.Duration("timeout", 5*time.Second, "Maximum wait for pre-launch cloud pull")
	_ = fs.Parse(args)

	cmdArgs := fs.Args()
	if len(cmdArgs) > 0 && cmdArgs[0] == "--" {
		cmdArgs = cmdArgs[1:]
	}
	if len(cmdArgs) == 0 {
		fmt.Fprintln(os.Stderr, "usage: savehub-agent pre-launch [--timeout 5s] -- <eden-command> [args...]")
		os.Exit(2)
	}

	res := agent.RequestPreLaunchSync(*sockPath, *timeout)
	log.Printf("[pre-launch] sync check result=%s; launching %s", res, cmdArgs[0])

	if err := agent.ExecTarget(cmdArgs); err != nil {
		log.Fatalf("[pre-launch] exec %q failed: %v", cmdArgs[0], err)
	}
}

func runSyncOnce(args []string) {
	fs := flag.NewFlagSet("sync-once", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfigPath(), "Path to agent config.yaml")
	_ = fs.Parse(args)

	cfg, err := agent.LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("load config %s failed: %v", *cfgPath, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	ag := agent.New(cfg)
	ag.Reconcile(ctx)
}

func runStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfigPath(), "Path to agent config.yaml")
	_ = fs.Parse(args)

	cfg, err := agent.LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("load config %s failed: %v", *cfgPath, err)
	}
	ag := agent.New(cfg)
	rep := ag.ProbeStatus(context.Background())
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}

func runSelfUpdate(args []string) {
	fs := flag.NewFlagSet("self-update", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfigPath(), "Path to agent config.yaml")
	_ = fs.Parse(args)

	cfg, err := agent.LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("load config %s failed: %v", *cfgPath, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	ag := agent.New(cfg)
	updated, meta, err := ag.SelfUpdate(ctx, "")
	if err != nil {
		log.Fatalf("self-update failed: %v", err)
	}
	if !updated {
		fmt.Printf("savehub-agent %s is already up to date (sha256=%s)\n", agent.AgentVersion, meta.SHA256)
		return
	}
	fmt.Printf("savehub-agent updated to server version %s (sha256=%s). Restart service with: systemctl --user restart savehub-agent.service\n",
		meta.ServerVersion, meta.SHA256)
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `SaveHub LAN Steam Deck Agent (%s)

Usage:
  savehub-agent run [--config ~/.config/savehub-agent/config.yaml]
  savehub-agent pre-launch [--timeout 5s] -- <eden-command> [args...]
  savehub-agent sync-once [--config ...]
  savehub-agent status [--config ...]
  savehub-agent self-update [--config ...]
  savehub-agent version
`, agent.AgentVersion)
}
