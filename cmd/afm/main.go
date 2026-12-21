// Command afm is the AgenticForeman command line.
package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/DesiPwr/agenticforeman/internal/app"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/webui"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run wires the process into the CLI. It is split from main so the wiring is
// tested; main only adds os.Exit, which a test cannot call.
func run(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a := cli.App{
		Version:      cli.VersionFromBuildInfo(debug.ReadBuildInfo()),
		UI:           webui.Files() != nil,
		Stdin:        os.Stdin,
		Stdout:       stdout,
		Stderr:       stderr,
		SelfUpdateFn: app.SelfUpdate,
		HubFn:        app.Hub,
		WorkerRunFn:  app.WorkerRun,
		HookFn:       app.Hook,
		ServeFn:      app.Serve,
		PackCheckFn:  app.PackCheck,
		Connect:      app.Connect,
		ServersFn:    app.Servers,
		SetupFn:      app.Setup,
		StartFn:      app.StartServer,
		OpenURL:      app.OpenBrowser,
		Getenv:       os.Getenv,
		// A worker machine's link to its conductor.
		WorkerConnectFn: app.WorkerConnect,
	}
	return a.Run(ctx, args)
}
