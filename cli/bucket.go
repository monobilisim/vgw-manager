package cli

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/services"
	"github.com/monobilisim/vgw-manager/size"
)

func usageText(b models.Bucket) string {
	if p := services.UsagePercent(b); p >= 0 {
		return fmt.Sprintf("%d%%", p)
	}
	return "-"
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func (a *app) bucketCmd() *cobra.Command {
	c := &cobra.Command{Use: "bucket", Aliases: []string{"b"}, Short: "Manage buckets", PersistentPreRunE: a.needSvc}

	var sortBy, customer string
	var noQuota bool
	list := &cobra.Command{Use: "list", Aliases: []string{"ls"}, Short: "List buckets with owner, quota and usage", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		bs, err := a.svc.ListBuckets()
		if err != nil {
			return err
		}
		naming := a.cfg.Limits.Naming
		bs = slices.DeleteFunc(bs, func(b models.Bucket) bool {
			return noQuota && services.UsagePercent(b) >= 0 || customer != "" && services.CustomerOf(naming, b.Name) != customer
		})
		switch sortBy {
		case "usage":
			// Buckets without a quota (-1) come first.
			slices.SortStableFunc(bs, func(x, y models.Bucket) int {
				px, py := services.UsagePercent(x), services.UsagePercent(y)
				if px < 0 || py < 0 {
					return px - py
				}
				return py - px
			})
		case "size":
			slices.SortStableFunc(bs, func(x, y models.Bucket) int { return cmp.Compare(y.UsedBytes, x.UsedBytes) })
		case "name":
		default:
			return fmt.Errorf("unknown --sort %q (name, usage, size)", sortBy)
		}
		if a.jsonOut {
			return a.printJSON(bs)
		}
		w := a.table()
		fmt.Fprintln(w, "NAME\tOWNER\tPUBLIC\tQUOTA\tUSED\tUSE%")
		for _, b := range bs {
			owner := b.Owner
			if owner == "" {
				owner = "-"
			}
			public := ""
			if b.Public {
				public = "public"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", b.Name, owner, public, b.Quota, b.Used, usageText(b))
		}
		return w.Flush()
	}}
	list.Flags().StringVar(&sortBy, "sort", "name", "name|usage|size (usage lists buckets without quota first)")
	list.Flags().BoolVar(&noQuota, "no-quota", false, "only buckets without a quota")
	list.Flags().StringVar(&customer, "customer", "", "only buckets of this customer")

	info := &cobra.Command{Use: "info <bucket>", Short: "Show a bucket with its access", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		b, err := a.svc.GetBucket(args[0])
		if err != nil {
			return err
		}
		if a.jsonOut {
			return a.printJSON(b)
		}
		fmt.Fprintf(a.out, "Name:       %s\nCustomer:   %s\nOwner:      %s\nDataset:    %s\nMountpoint: %s\nQuota:      %s\nUsed:       %s (%s)\nAvailable:  %s\nPublic:     %s\n",
			b.Name, cmp.Or(b.Customer, "-"), cmp.Or(b.Owner, "-"), yesNo(b.Dataset), b.Mountpoint, b.Quota, b.Used, usageText(b.Bucket), b.Available, yesNo(b.Public))
		if b.Access != nil {
			for _, g := range b.Access.ACLPublicGrants {
				fmt.Fprintf(a.out, "ACL:        %s granted to all users\n", g.Permission)
			}
			if b.Access.Policy != "" {
				fmt.Fprintf(a.out, "Policy:\n%s\n", b.Access.Policy)
			}
		}
		return nil
	}}

	var req models.BucketCreateRequest
	create := &cobra.Command{Use: "create <bucket>", Short: "Create a bucket with a quota", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		req.Name = args[0]
		res, err := a.svc.CreateBucket(req)
		if err != nil {
			return err
		}
		return a.done(res, res.Warnings, func() {
			fmt.Fprintf(a.out, "Bucket %s created with quota %s", res.Name, res.Quota)
			if res.Owner != "" {
				fmt.Fprintf(a.out, " and owner %s", res.Owner)
			}
			fmt.Fprintln(a.out, ".")
		})
	}}
	create.Flags().StringVar(&req.Quota, "quota", "", "quota, e.g. 2T (binary units like ZFS; default limits.quota.default)")
	create.Flags().BoolVar(&req.Unlimited, "no-quota", false, "create without a quota (only if limits.quota.required is false)")
	create.Flags().StringVar(&req.Owner, "owner", "", "owner access key")

	quota := &cobra.Command{Use: "quota <bucket> <size|none>", Short: "Change a bucket's ZFS quota", Args: cobra.ExactArgs(2), RunE: func(_ *cobra.Command, args []string) error {
		input, unlimited := args[1], strings.EqualFold(args[1], "none")
		if unlimited {
			input = ""
		}
		res, err := a.svc.SetQuota(args[0], input, unlimited)
		if err != nil {
			return err
		}
		return a.done(res, res.Warnings, func() {
			fmt.Fprintf(a.out, "Quota of %s changed from %s to %s.\n", res.Bucket, quotaText(res.Old), quotaText(res.New))
		})
	}}

	del := &cobra.Command{Use: "delete <bucket>", Aliases: []string{"rm"}, Short: "Delete an empty bucket", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		if err := a.confirm(fmt.Sprintf("Delete bucket %s?", args[0])); err != nil {
			return err
		}
		via, err := a.svc.DeleteBucket(args[0])
		if err != nil {
			return err
		}
		return a.done(map[string]any{"bucket": args[0], "deleted": true, "via": via}, nil, func() {
			fmt.Fprintf(a.out, "Bucket %s deleted (via %s).\n", args[0], via)
		})
	}}

	var keepPolicy bool
	owner := &cobra.Command{Use: "owner <bucket> <owner>", Short: "Change a bucket's owner", Args: cobra.ExactArgs(2), RunE: func(_ *cobra.Command, args []string) error {
		warnings, err := a.svc.ChangeOwner(args[0], args[1], keepPolicy)
		if err != nil {
			return err
		}
		return a.done(map[string]any{"bucket": args[0], "owner": args[1], "warnings": warnings}, warnings, func() {
			fmt.Fprintf(a.out, "Owner of %s changed to %s.\n", args[0], args[1])
		})
	}}
	owner.Flags().BoolVar(&keepPolicy, "keep-policy", true, "apply the bucket policy again after the change (the gateway deletes it)")

	var publicOwner string
	public := &cobra.Command{Use: "public <bucket>", Short: "Allow anonymous read access (public-read policy)", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		if err := a.confirm(fmt.Sprintf("Objects in %s become readable by anyone.", args[0])); err != nil {
			return err
		}
		if err := a.svc.MakePublic(args[0], publicOwner); err != nil {
			return err
		}
		return a.done(map[string]any{"bucket": args[0], "public": true}, nil, func() {
			fmt.Fprintf(a.out, "Bucket %s is public.\n", args[0])
		})
	}}
	public.Flags().StringVar(&publicOwner, "owner", "", "owner to keep write access in the policy (default: the bucket owner)")

	private := &cobra.Command{Use: "private <bucket>", Short: "Remove the bucket policy and public ACL grants", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		changed, err := a.svc.MakePrivate(args[0])
		if err != nil {
			return err
		}
		return a.done(map[string]any{"bucket": args[0], "public": false, "changed": changed}, nil, func() {
			if changed {
				fmt.Fprintf(a.out, "Bucket %s is private.\n", args[0])
			} else {
				fmt.Fprintf(a.out, "Bucket %s has no policy or public ACL grant.\n", args[0])
			}
		})
	}}

	c.AddCommand(list, info, create, quota, del, owner, public, private)
	return c
}

func quotaText(b int64) string {
	if b == 0 {
		return "none"
	}
	return size.Format(b)
}
