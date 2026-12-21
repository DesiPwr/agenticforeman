// Command afm-e2e-seed fills an end-to-end server's store so its operator
// feed holds every kind of item (see internal/e2eseed). Only the e2e suite
// runs it: afm-e2e-seed -store <afm.db> -repo <owner/name>. With -switches
// it leaves the Setup screen's switches fixture instead, and with
// -scenario <name> one daily-path flow's fixture. With -report
// <machine> -conductor <url> it reports this machine's figures as that
// approved worker until stopped.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/e2eseed"
)

func main() {
	path := flag.String("store", "", "the server's store")
	repo := flag.String("repo", "", "the GitHub repo of the server's kept project")
	switches := flag.Bool("switches", false, "leave the switches fixture's pull requests instead")
	scenario := flag.String("scenario", "", "leave this daily-path flow's fixture instead")
	machine := flag.String("machine", "", "keep an approved worker machine, name=key fingerprint, instead")
	work := flag.String("machine-work", "", "put this joined machine online, building a ticket, with figures and step times, instead")
	finish := flag.String("machine-finish", "", "finish the running work of this machine instead")
	report := flag.String("report", "", "report this machine's figures as this approved worker until stopped, instead")
	conductor := flag.String("conductor", "", "with -report, the conductor's address")
	figures := flag.String("figures", "", "with -report, a file of figures to set on each report")
	every := flag.Duration("every", time.Second, "with -report, how often to report")
	flag.Parse()
	seed := e2eseed.Seed
	switch {
	case *report != "":
		seed = func(ctx context.Context, path, _ string) error {
			ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
			defer stop()
			return reportWorker(ctx, reportOptions{Machine: *report, Conductor: *conductor, Store: path, Figures: *figures, Every: *every})
		}
	case *work != "":
		seed = func(ctx context.Context, path, repo string) error {
			return e2eseed.SeedMachineWork(ctx, path, repo, *work)
		}
	case *finish != "":
		seed = func(ctx context.Context, path, _ string) error {
			return e2eseed.FinishMachineWork(ctx, path, *finish)
		}
	case *machine != "":
		seed = func(ctx context.Context, path, _ string) error {
			return e2eseed.SeedMachine(ctx, path, *machine)
		}
	case *scenario != "":
		seed = func(ctx context.Context, path, repo string) error {
			return e2eseed.SeedScenario(ctx, path, repo, *scenario)
		}
	case *switches:
		seed = e2eseed.SeedSwitches
	}
	if err := seed(context.Background(), *path, *repo); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
