package screen

import (
	"context"
	"fmt"
	"strconv"

	etui "github.com/locusipse/etui-go"

	"github.com/locusipse/legatus/internal/manifest"
	"github.com/locusipse/legatus/internal/tool"
)

// services lists what lgts ps lists.
func (s *Source) services(ctx context.Context, l *lines) {
	if s.Services.Viewers == "" {
		l.note("viewers", "Viewers cannot be listed: the home's path is too long for a socket.",
			"A shorter LEGATUS_HOME lets them be found.")
	}
	list, err := s.Services.List(ctx)
	if err != nil {
		l.trouble(ctx, "every service", err)
	}
	for i, v := range list {
		name := tool.Line(v.Name, pathMax)
		pid := "-"
		if v.PID > 0 {
			pid = strconv.Itoa(v.PID)
		}
		state := tool.Line(v.State, saidMax)
		l.add(etui.Item{ID: fmt.Sprintf("service-%d-%d", v.PID, i), Title: name + "  pid " + pid + "  " + state},
			fmt.Sprintf("%s\nPID: %s\nState: %s\n\nTo stop it, type: lgts stop\n%s", name, pid, state, s.Unseen))
	}
	if len(list) == 0 && err == nil {
		l.note("none", "No services are running.", s.Unseen)
	}
}

// install shows what the install's own record says. It asks no network.
func (s *Source) install(l *lines) {
	m, err := manifest.Read(s.Home)
	if err != nil {
		l.trouble(context.Background(), "the install", err)
		return
	}
	about := fmt.Sprintf("Installed in %s\nOn: %s\nFrom: %s\n\n"+
		"To verify it and look for another release, type: lgts check\nTo update, type: lgts update",
		tool.Line(s.Home, pathMax), tool.Line(m.InstalledAt, nameMax), tool.Line(m.Source, pathMax))
	l.note("release", "release "+tool.Line(m.Release, nameMax), about)
	for _, c := range m.Components {
		line := tool.Line(c.Name, nameMax) + " " + tool.Line(c.Version, nameMax)
		l.note("component-"+c.Name, line, fmt.Sprintf("%s\nFrom: %s, tag %s", line, tool.Line(c.Repo, pathMax), tool.Line(c.Tag, nameMax)))
	}
}
