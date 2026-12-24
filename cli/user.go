package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/services"
)

func (a *app) userCmd() *cobra.Command {
	c := &cobra.Command{Use: "user", Aliases: []string{"u"}, Short: "Manage gateway users", PersistentPreRunE: a.needSvc}

	list := &cobra.Command{Use: "list", Aliases: []string{"ls"}, Short: "List users with their secrets", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		users, err := a.svc.Users.ListUsers()
		if err != nil {
			return err
		}
		if a.jsonOut {
			return a.printJSON(users)
		}
		w := a.table()
		fmt.Fprintln(w, "ACCESS\tSECRET\tROLE")
		for _, u := range users {
			fmt.Fprintf(w, "%s\t%s\t%s\n", u.Access, u.Secret, u.Role)
		}
		return w.Flush()
	}}

	info := &cobra.Command{Use: "info <access>", Short: "Show a user", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		u, err := a.svc.Users.GetUser(args[0])
		if err != nil {
			return err
		}
		if a.jsonOut {
			return a.printJSON(u)
		}
		fmt.Fprintf(a.out, "Access:     %s\nSecret:     %s\nRole:       %s\nUser ID:    %d\nGroup ID:   %d\nProject ID: %d\n",
			u.Access, u.Secret, u.Role, u.UserID, u.GroupID, u.ProjectID)
		return nil
	}}

	var req models.UserCreateRequest
	create := &cobra.Command{Use: "create <access>", Short: "Create a user (secret generated unless --secret)", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		req.Access = args[0]
		generated := req.Secret == ""
		if generated {
			req.Secret = services.GenerateSecretKey()
		}
		if err := a.svc.CreateUser(req); err != nil {
			return err
		}
		res := map[string]any{"access": req.Access, "secret": req.Secret, "role": req.Role, "secretGenerated": generated}
		return a.done(res, nil, func() {
			fmt.Fprintf(a.out, "User %s created with role %s.\nSecret: %s\n", req.Access, req.Role, req.Secret)
		})
	}}
	f := create.Flags()
	f.StringVar(&req.Secret, "secret", "", "secret key (default: generated)")
	f.StringVar(&req.Role, "role", "user", "user, userplus or admin")
	f.IntVar(&req.UserID, "uid", 0, "POSIX user ID")
	f.IntVar(&req.GroupID, "gid", 0, "POSIX group ID")
	f.IntVar(&req.ProjectID, "project-id", 0, "project ID")

	var upd models.UserUpdateRequest
	var newSecret bool
	update := &cobra.Command{Use: "update <access>", Short: "Change a user's secret and/or role", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		upd.Access = args[0]
		if newSecret {
			if upd.Secret != "" {
				return errors.New("use either --secret or --new-secret")
			}
			upd.Secret = services.GenerateSecretKey()
		}
		if upd.Secret == "" && upd.Role == "" {
			return errors.New("nothing to change: give --secret, --new-secret or --role")
		}
		if err := a.svc.UpdateUser(upd); err != nil {
			return err
		}
		res := map[string]any{"access": upd.Access}
		if upd.Secret != "" {
			res["secret"] = upd.Secret
		}
		if upd.Role != "" {
			res["role"] = upd.Role
		}
		return a.done(res, nil, func() {
			fmt.Fprintf(a.out, "User %s updated.\n", upd.Access)
			if upd.Secret != "" {
				fmt.Fprintf(a.out, "Secret: %s\n", upd.Secret)
			}
		})
	}}
	update.Flags().StringVar(&upd.Secret, "secret", "", "new secret key")
	update.Flags().BoolVar(&newSecret, "new-secret", false, "generate a new secret key")
	update.Flags().StringVar(&upd.Role, "role", "", "new role: user, userplus or admin")

	del := &cobra.Command{Use: "delete <access>", Aliases: []string{"rm"}, Short: "Delete a user", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		if err := a.confirm(fmt.Sprintf("Delete user %s?", args[0])); err != nil {
			return err
		}
		warnings, err := a.svc.DeleteUser(args[0])
		if err != nil {
			return err
		}
		return a.done(map[string]any{"access": args[0], "deleted": true, "warnings": warnings}, warnings, func() {
			fmt.Fprintf(a.out, "User %s deleted.\n", args[0])
		})
	}}

	c.AddCommand(list, info, create, update, del)
	return c
}
