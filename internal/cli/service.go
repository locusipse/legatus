package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"text/tabwriter"

	"github.com/locusipse/legatus/internal/home"
	"github.com/locusipse/legatus/internal/service"
)

// toolName accepts the name of a tool.
func toolName(name string) string {
	if _, ok := home.Lookup(name); ok {
		return ""
	}
	return "not a tool: forma, planar or centurion"
}

// services says where this install's services are.
func (a *app) services() (service.Set, error) {
	_, dir, err := locate()
	if err != nil {
		return service.Set{}, err
	}
	for _, n := range settingNotices(dir) {
		a.say("%s", n)
	}
	set := serviceSet(dir)
	if set.Viewers == "" {
		a.say("%s is too long a path for a socket, so viewers cannot be listed or stopped", filepath.Join(dir, "run"))
	}
	return set, nil
}

// serviceSet is where the services of the install in dir are. It has no
// Viewers when their folder's path is too long for a socket.
func serviceSet(dir string) service.Set {
	set := service.Set{
		Centurion: filepath.Join(dir, "centurion"),
		CLI:       filepath.Join(dir, "current", "centurion", "bin", "centurion"),
		Viewers:   filepath.Join(dir, "run"),
	}
	if !service.SocketsFit(set.Viewers) {
		set.Viewers = ""
	}
	return set
}

// unseen says what ps and stop cannot find.
const unseen = "Viewers are found only when started through this install's programs. Planar runs no service."

func (a *app) ps(ctx context.Context, _ *noArgs) error {
	set, err := a.services()
	if err != nil {
		return err
	}
	list, err := set.List(ctx)
	if len(list) == 0 && err == nil {
		fmt.Fprintln(a.stdout, "No services are running.")
	}
	if len(list) > 0 {
		w := tabwriter.NewWriter(a.stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "SERVICE\tPID\tSTATE")
		for _, s := range list {
			pid := "-"
			if s.PID > 0 {
				pid = strconv.Itoa(s.PID)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", s.Name, pid, s.State)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	a.say("%s", unseen)
	return err
}

func (a *app) stop(ctx context.Context, args *stopArgs) error {
	set, err := a.services()
	if err != nil {
		return err
	}
	tool := ""
	if args.Tool != nil {
		tool = *args.Tool
	}
	if tool == "planar" {
		fmt.Fprintln(a.stdout, "Planar runs no service.")
		return nil
	}
	stopped := 0
	err = set.Stop(ctx, tool, func(s service.Service) {
		stopped++
		fmt.Fprintf(a.stdout, "Stopped %s (pid %d)\n", s.Name, s.PID)
	})
	if stopped == 0 && err == nil {
		fmt.Fprintln(a.stdout, "No matching services are running.")
	}
	a.say("%s", unseen)
	return err
}
