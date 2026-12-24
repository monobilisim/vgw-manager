package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/monobilisim/vgw-manager/api"
	"github.com/monobilisim/vgw-manager/config"
	"github.com/monobilisim/vgw-manager/services"
)

func (a *app) provisionCmd() *cobra.Command {
	var req services.ProvisionRequest
	c := &cobra.Command{Use: "provision <bucket> --access <access>", Short: "Create a user and a bucket owned by it", Args: cobra.ExactArgs(1), PersistentPreRunE: a.needSvc,
		RunE: func(_ *cobra.Command, args []string) error {
			req.Bucket = args[0]
			res, err := a.svc.Provision(req)
			if err != nil {
				return err
			}
			return a.done(res, res.Warnings, func() {
				fmt.Fprintf(a.out, "User %s created with role %s.\nSecret: %s\nBucket %s created with quota %s and owner %s.\n",
					res.Access, res.Role, res.Secret, res.Bucket, res.Quota, res.Owner)
			})
		}}
	f := c.Flags()
	f.StringVar(&req.Access, "access", "", "access key of the new user (required)")
	f.StringVar(&req.Secret, "secret", "", "secret key (default: generated)")
	f.StringVar(&req.Role, "role", "user", "user, userplus or admin")
	f.StringVar(&req.Quota, "quota", "", "quota, e.g. 2T (default limits.quota.default)")
	f.StringVar(&req.Owner, "owner", "", "bucket owner (default: the new user)")
	f.IntVar(&req.UserID, "uid", 0, "POSIX user ID")
	f.IntVar(&req.GroupID, "gid", 0, "POSIX group ID")
	f.IntVar(&req.ProjectID, "project-id", 0, "project ID")
	c.MarkFlagRequired("access")
	return c
}

func (a *app) auditCmd() *cobra.Command {
	return &cobra.Command{Use: "audit", Short: "Check buckets, users and the pool against the limits (exit 0 ok, 1 warn, 2 crit)", Args: cobra.NoArgs, PersistentPreRunE: a.needSvc,
		RunE: func(*cobra.Command, []string) error {
			findings, err := a.svc.Audit()
			if err != nil {
				return err
			}
			if a.jsonOut {
				if findings == nil {
					findings = []services.Finding{}
				}
				if err := a.printJSON(findings); err != nil {
					return err
				}
			} else if len(findings) == 0 {
				fmt.Fprintln(a.out, "no findings")
			} else {
				w := a.table()
				fmt.Fprintln(w, "SEVERITY\tKIND\tTARGET\tMESSAGE")
				for _, f := range findings {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", f.Severity, f.Kind, f.Target, f.Message)
				}
				w.Flush()
			}
			if code := services.ExitCode(findings); code != 0 {
				return exitError{code}
			}
			return nil
		}}
}

func (a *app) serveCmd() *cobra.Command {
	var listen string
	c := &cobra.Command{Use: "serve", Short: "Serve the HTTP API", Args: cobra.NoArgs, PersistentPreRunE: a.needSvc,
		RunE: func(*cobra.Command, []string) error {
			token, err := a.cfg.Token()
			if err != nil {
				return err
			}
			if len(token) < 32 {
				return errors.New("an apiToken of at least 32 characters is required to serve the API")
			}
			if listen == "" {
				listen = a.cfg.APIListen
			}
			if host, _, err := net.SplitHostPort(listen); err != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
				return fmt.Errorf("listen address %q is not a loopback address", listen)
			}
			srv := api.NewServer(a.base, token)
			srv.Addr = listen
			return serve(srv)
		}}
	c.Flags().StringVar(&listen, "listen", "", "listen address (default apiListen, 127.0.0.1:8080)")
	return c
}

// serve runs srv until SIGINT or SIGTERM, then shuts it down within 10 seconds.
func serve(srv *http.Server) error {
	errc := make(chan error, 1)
	go func() {
		slog.Info("API server listening", "addr", srv.Addr)
		errc <- srv.ListenAndServe()
	}()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	slog.Info("API server stopped")
	return nil
}

func (a *app) configCmd() *cobra.Command {
	c := &cobra.Command{Use: "config", Short: "Show or create the config file"}
	show := &cobra.Command{Use: "show", Short: "Print the active config (secrets hidden)", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		cfg, err := config.Load(a.configPath)
		if err != nil {
			return err
		}
		for _, s := range []*string{&cfg.AdminSecret, &cfg.APIToken} {
			if *s != "" {
				*s = "***"
			}
		}
		fmt.Fprintln(a.errOut, "# "+cfg.Path())
		if a.jsonOut {
			return a.printJSON(cfg)
		}
		return yaml.NewEncoder(a.out).Encode(cfg)
	}}
	initCmd := &cobra.Command{Use: "init", Short: "Write a config file with the default limits", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		cfg, err := config.Load(a.configPath)
		if err != nil {
			return err
		}
		if _, err := os.Stat(cfg.Path()); err == nil {
			return fmt.Errorf("%s already exists", cfg.Path())
		}
		if a.dryRun {
			fmt.Fprintln(a.out, "dry run, would write", cfg.Path())
			return nil
		}
		if err := cfg.Save(); err != nil {
			return err
		}
		fmt.Fprintln(a.out, "wrote", cfg.Path())
		return nil
	}}
	c.AddCommand(show, initCmd)
	return c
}

func (a *app) updateCmd() *cobra.Command {
	return &cobra.Command{Use: "update", Short: "Update the binary to the latest release", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		latest, updated, err := services.SelfUpdate(a.version)
		if err != nil {
			return err
		}
		if updated {
			fmt.Fprintf(a.out, "Updated to %s. Please re-run the command.\n", latest)
		} else {
			fmt.Fprintf(a.out, "Already up to date (%s).\n", latest)
		}
		return nil
	}}
}

func (a *app) versionCmd() *cobra.Command {
	return &cobra.Command{Use: "version", Short: "Print the version", Args: cobra.NoArgs, Run: func(*cobra.Command, []string) {
		fmt.Fprintf(a.out, "vgw-manager %s\n", a.version)
	}}
}
