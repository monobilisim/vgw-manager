// Package cli is the command-line interface of vgw-manager.
package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"

	"github.com/monobilisim/vgw-manager/config"
	"github.com/monobilisim/vgw-manager/services"
	"github.com/monobilisim/vgw-manager/ui"
)

type app struct {
	version    string
	configPath string
	jsonOut    bool
	dryRun     bool
	yes        bool

	in          io.Reader
	out, errOut io.Writer

	cfg *config.Config
	// base is the loaded service; svc is base or its dry-run copy.
	base *services.Service
	svc  *services.Service
}

// exitError carries a specific exit code (used by audit).
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit %d", e.code) }

// Execute runs the command line and returns the process exit code.
func Execute(version string) int {
	a := &app{version: version, in: os.Stdin, out: os.Stdout, errOut: os.Stderr}
	return a.run(os.Args[1:])
}

func (a *app) run(args []string) int {
	root := a.rootCmd()
	root.SetArgs(args)
	root.SetOut(a.out)
	root.SetErr(a.errOut)
	if err := root.Execute(); err != nil {
		var ee exitError
		if errors.As(err, &ee) {
			return ee.code
		}
		fmt.Fprintln(a.errOut, "error:", err)
		return 1
	}
	return 0
}

func (a *app) rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "vgw-manager",
		Short:         "Manage VersityGW users and ZFS-backed buckets",
		Version:       a.version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if err := a.load(); err != nil {
				return err
			}
			_, err := tea.NewProgram(ui.NewModel(a.svc), tea.WithAltScreen()).Run()
			return err
		},
	}
	pf := root.PersistentFlags()
	pf.StringVar(&a.configPath, "config", "", "config file (default: $VGW_CONFIG_PATH or "+config.DefaultConfigPath+")")
	pf.BoolVar(&a.jsonOut, "json", false, "print JSON")
	pf.BoolVar(&a.dryRun, "dry-run", false, "run all checks and show what would change, change nothing")
	pf.BoolVarP(&a.yes, "yes", "y", false, "do not ask for confirmation")

	root.AddCommand(a.userCmd(), a.bucketCmd(), a.provisionCmd(), a.auditCmd(), a.serveCmd(), a.configCmd(), a.updateCmd(), a.versionCmd())
	return root
}

// load reads and validates the config and creates the service once.
func (a *app) load() error {
	if a.base == nil {
		cfg, err := config.Load(a.configPath)
		if err != nil {
			return err
		}
		if err := cfg.Validate(); err != nil {
			return fmt.Errorf("invalid configuration: %w", err)
		}
		a.cfg, a.base = cfg, services.New(cfg)
	}
	a.svc = a.base
	if a.dryRun {
		a.svc = a.base.DryRun()
	}
	return nil
}

// needSvc is a PersistentPreRunE for commands that use the gateway or ZFS.
func (a *app) needSvc(*cobra.Command, []string) error { return a.load() }

func (a *app) printJSON(v any) error {
	enc := json.NewEncoder(a.out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func (a *app) table() *tabwriter.Writer { return tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0) }

// confirm asks for "yes" unless --yes or --dry-run is set.
func (a *app) confirm(prompt string) error {
	if a.yes || a.dryRun {
		return nil
	}
	fmt.Fprintf(a.errOut, "%s Type 'yes' to continue: ", prompt)
	line, _ := bufio.NewReader(a.in).ReadString('\n')
	if strings.TrimSpace(line) != "yes" {
		return errors.New("aborted")
	}
	return nil
}

func (a *app) warn(msgs []string) {
	for _, m := range msgs {
		fmt.Fprintln(a.errOut, "warning:", m)
	}
}

// done prints the result of a change: the planned actions in a dry run,
// otherwise v as JSON or the text from the text function.
func (a *app) done(v any, warnings []string, text func()) error {
	if a.svc.IsDryRun() {
		actions := a.svc.Planned()
		if a.jsonOut {
			return a.printJSON(map[string]any{"dryRun": true, "actions": actions, "warnings": warnings})
		}
		a.warn(warnings)
		fmt.Fprintln(a.out, "dry run, nothing changed. Would run:")
		for _, act := range actions {
			fmt.Fprintln(a.out, "  "+act)
		}
		return nil
	}
	if a.jsonOut {
		return a.printJSON(v)
	}
	a.warn(warnings)
	text()
	return nil
}
