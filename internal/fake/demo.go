package fake

import (
	"github.com/monobilisim/vgw-manager/models"
	"github.com/monobilisim/vgw-manager/services"
)

const (
	gib = int64(1) << 30
	tib = int64(1) << 40
)

// Demo returns a world with made-up customers that shows every state the TUI
// draws: public by policy and by ACL, no owner, no dataset, almost full, no quota.
func Demo(dir string) *World {
	w := New(dir)
	for _, u := range []models.User{
		{Access: "admin", Secret: "demo-secret", Role: "admin"},
		{Access: "acme", Secret: "Xq3vN8pLr2TfYc7KmWb4Hs9dJg6Ze1Ua0Ro5Ei", Role: "user", UserID: 1001, GroupID: 1001},
		{Access: "acme-prod", Secret: "Lk9Pm2Qw7Ex4Rt1Yu6Io3As8Df5Gh0Jk2Zx7Cv", Role: "user", UserID: 1002, GroupID: 1001},
		{Access: "beta", Secret: "Bn4Vc8Xz1Lk5Jh9Gf2Ds6Aq3Wp7Oe0Ri4Tu8Ym", Role: "userplus", UserID: 1003, GroupID: 1003},
		{Access: "gamma", Secret: "Gm7Hn2Bv5Cx9Zl3Kj6Ph1Og4If8Ue0Yd2Ts5Ra", Role: "user", UserID: 1004, GroupID: 1004, ProjectID: 7},
		{Access: "old-test", Secret: "Ot1Es9Tq4Wr7Ty2Ui5Op8As3Df6Gh0Jk1Lz4Xc", Role: "user"},
	} {
		w.AddUser(u)
	}
	public, _ := services.GeneratePublicPolicy("acme-prod", "acme-prod")
	for _, b := range []Bucket{
		{Name: "acme-logo", Owner: "acme", Dataset: true, Quota: 2 * tib, Used: 1660 * gib},
		{Name: "acme-prod", Owner: "acme-prod", Dataset: true, Quota: 30 * tib, Used: 9318 * gib, Policy: public},
		{Name: "acme-backup", Owner: "acme", Dataset: true, Quota: 5 * tib, Used: 4966 * gib},
		{Name: "beta-backup", Owner: "beta", Dataset: true, Used: 412 * gib},
		{Name: "beta-media", Owner: "beta", Dataset: true, Quota: 5 * tib, Used: 310 * gib, ACLPublic: []string{"READ"}},
		{Name: "beta-archive", Owner: "beta", Dataset: true, Quota: 1 * tib},
		{Name: "gamma-data", Owner: "gamma", Dataset: true, Quota: 40 * tib, Used: 12 * tib},
		{Name: "gamma-old", Owner: "gamma", Used: 3 * gib},
		{Name: "tmp-x", Dataset: true, Quota: 1 * tib, Used: 20 * gib},
	} {
		w.AddBucket(b)
	}
	return w
}
