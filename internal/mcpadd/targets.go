package mcpadd

import (
	"errors"
	"strings"
)

// target is one client config that a command reads or writes.
type target struct {
	c    *Client
	path string
}

// selected returns the clients named by --client. With no --client it gives
// Claude Desktop, or every client when defaultAll is set (and no
// --config-path, which always means one client).
func (o Options) selected(defaultAll bool) (clients []*Client, all bool, err error) {
	if strings.TrimSpace(o.Client) != "" {
		clients, all, err = ParseClients(o.Client)
	} else if defaultAll && o.ConfigPath == "" {
		clients, all = Clients, true
	} else {
		clients = []*Client{ClaudeDesktop}
	}
	if err == nil && o.ConfigPath != "" && len(clients) != 1 {
		err = errors.New("--config-path needs exactly one --client")
	}
	return clients, all, err
}

// detected returns a target for each client whose config is found.
func detected(clients []*Client) []target {
	var out []target
	for _, c := range clients {
		if p, err := configPath(c, ""); err == nil {
			out = append(out, target{c, p})
		}
	}
	return out
}

func errNoClient(clients []*Client) error {
	names := make([]string, len(clients))
	for i, c := range clients {
		names[i] = c.Name
	}
	what := "did not find " + names[0]
	if len(names) > 1 {
		what = "found neither " + strings.Join(names, " nor ")
	}
	return errors.New(what + ".\n" +
		"  Start the app at least once (it creates its settings folder then), and run this again.\n" +
		"  Or point to its config file with --client and --config-path")
}

// addTargets returns the configs `mcp add` writes to. Without --client it
// uses the apps where dir is already registered if any; otherwise the apps
// that are installed: the only one, or, when there are more, the ones the
// user picks (all of them by default). With --client all, every installed
// app. A client named explicitly but not found is asked for.
func (u *UI) addTargets(opts Options, dir string) ([]target, error) {
	if strings.TrimSpace(opts.Client) == "" && opts.ConfigPath == "" {
		found := detected(Clients)
		switch len(found) {
		case 0:
			return nil, errNoClient(Clients)
		case 1:
			u.Printf("  Adding to %s (the only supported app found).\n", found[0].c.Name)
			return found, nil
		}
		if dir != "" {
			var existing []target
			for _, t := range found {
				refs, err := ourServers(t.path)
				if err != nil {
					continue
				}
				for _, e := range refs {
					if e.isForHere(dir) {
						existing = append(existing, t)
						break
					}
				}
			}
			if len(existing) > 0 {
				return existing, nil
			}
		}
		names := make([]string, len(found))
		for i, t := range found {
			names[i] = t.c.Name
		}
		all := "All of them"
		if len(found) == 2 {
			all = "Both"
		}
		choice := u.Choose("Found "+strings.Join(names, " and ")+". Add the server to:", append([]string{all}, names...), 0)
		if choice == 0 {
			return found, nil
		}
		return []target{found[choice-1]}, nil
	}

	clients, all, err := opts.selected(false)
	if err != nil {
		return nil, err
	}
	if all {
		ts := detected(clients)
		if len(ts) == 0 {
			return nil, errNoClient(clients)
		}
		return ts, nil
	}
	var ts []target
	for _, c := range clients {
		p, err := u.ResolveConfigPath(c, opts.ConfigPath)
		if err != nil {
			return nil, err
		}
		ts = append(ts, target{c, p})
	}
	return ts, nil
}

// manageTargets returns the configs `mcp remove` and `mcp status` look at:
// by default every client that is installed, never prompting.
func manageTargets(opts Options) ([]target, error) {
	clients, all, err := opts.selected(true)
	if err != nil {
		return nil, err
	}
	if all {
		ts := detected(clients)
		if len(ts) == 0 {
			return nil, errNoClient(clients)
		}
		return ts, nil
	}
	var ts []target
	for _, c := range clients {
		p, err := configPath(c, opts.ConfigPath)
		if err != nil {
			return nil, err
		}
		ts = append(ts, target{c, p})
	}
	return ts, nil
}
