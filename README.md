[![Contributors][contributors-shield]][contributors-url]
[![Forks][forks-shield]][forks-url]
[![Stargazers][stars-shield]][stars-url]
[![Issues][issues-shield]][issues-url]
[![GPL License][license-shield]][license-url]
[![Build Status][build-shield]][build-url]


<div align="center">
  <a href="https://mono.tr/">
    <img src="https://r2.mono.tr/logo/Mono-Logo.svg" width="340"/>
  </a>

  <h1 align="center">vgw-manager</h1>
</div>

`vgw-manager` manages VersityGW users and ZFS-backed buckets. Every bucket is a ZFS dataset with a quota; owners, policies and users go through the VersityGW admin API. The same rules apply in the CLI, the HTTP API and the TUI.

## Features

* Users: create, update (secret, role), delete, copy credentials in the TUI.
* Buckets: create with a required quota, change the quota, change the owner, make public or private, delete empty buckets.
* Provision: a user and a bucket owned by it in one step.
* Limits: quota min/max/default and bucket naming rules (customer prefix, pattern).
* Audit: buckets without quota or close to full, buckets without owner or dataset, public buckets.
* `--dry-run` and `--json` on every command.
* TUI with Buckets, Users, Audit and Settings tabs.

## Installation

Requirements: Linux with ZFS, VersityGW with the admin API, root (ZFS changes need it).

```bash
VERSION=$(curl -s https://api.github.com/repos/monobilisim/vgw-manager/releases/latest | grep -oP '"tag_name": "v\K[^"]+')
wget https://github.com/monobilisim/vgw-manager/releases/download/v${VERSION}/vgw-manager_${VERSION}_linux_amd64.tar.gz
tar xvf vgw-manager_${VERSION}_linux_amd64.tar.gz
sudo mv vgw-manager /usr/local/bin/
```

From source (Go 1.25+): `make build`, `make test`, `sudo make install`. Later updates: `vgw-manager update`.

## Configuration

The config file is `--config`, else `$VGW_CONFIG_PATH`, else `/etc/vgw-manager.yaml`. See [`vgw-manager.example.yaml`](vgw-manager.example.yaml). `vgw-manager config init` writes a file with the default limits; `vgw-manager config show` prints the active config with secrets hidden.

Environment variables override the file: `VGW_ADMIN_ACCESS`, `VGW_ADMIN_SECRET`, `VGW_ENDPOINT_URL`, `VGW_REGION`, `VGW_USERS_JSON_PATH`, `VGW_ZFS_POOL_BASE`, `VGW_MOUNT_BASE`, `VGW_API_LISTEN`, `VGW_API_TOKEN`.

### Limits

```yaml
limits:
  quota:
    required: true    # no bucket without a quota
    min: 1TiB
    max: 30TiB
    default: 1TiB     # used when no quota is given
  naming:
    customers: [acme, beta]   # names must start with "<customer>-"; empty turns the rule off
    pattern: ^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$
    enforce: error            # error refuses, warn creates and warns
  warnings:
    usageWarnPercent: 80
    usageCritPercent: 95
    poolFreePercent: 15
```

These are the defaults. Sizes are binary like ZFS: `2T`, `2TB` and `2TiB` are all 2 TiB. Bucket names also follow the S3 rule (3-63 characters, lowercase letters, digits, dots and hyphens, ending with a letter or digit). Existing quotas outside the limits are not changed; `audit` reports them.

## TUI

Run `vgw-manager` without arguments. Tabs: `1` Buckets, `2` Users, `3` Audit, `4` Settings. `:` lists every action by name, `/` filters, `r` refreshes, `?` shows all keys. `q` quits from a list, `esc` goes back, `ctrl+c` quits from anywhere.

* Buckets: `enter` details with access (policy and ACL, `v` raw policy), `n` new bucket or provision, `e` quota, `o` owner, `p`/`P` public/private, `d` delete, `s` sort.
* Users: `enter` details and owned buckets, `n` new, `e` edit, `c` copy access key and secret, `d` delete.
* Audit: `enter` opens the bucket or user, `f` opens the quota or owner form for the finding.
* Settings: edit the limits, `s` shows the changes and saves the config file.

Forms show what will run before you confirm. Deleting and making public ask you to type the name. With `--dry-run` the header shows `DRY RUN` and nothing changes.

## CLI

```bash
vgw-manager user list                      # with secrets
vgw-manager user info alice
vgw-manager user create alice --role user  # secret generated unless --secret
vgw-manager user update alice --new-secret # or --secret S, --role R
vgw-manager user delete alice

vgw-manager bucket list [--sort name|usage|size] [--no-quota] [--customer acme]
vgw-manager bucket info acme-data
vgw-manager bucket create acme-data --quota 2T --owner alice
vgw-manager bucket quota acme-data 3T      # or "none" when limits.quota.required is false
vgw-manager bucket owner acme-data bob     # --keep-policy=true by default
vgw-manager bucket public acme-data
vgw-manager bucket private acme-data
vgw-manager bucket delete acme-data

vgw-manager provision acme-data --access alice --quota 2T
vgw-manager audit
vgw-manager serve
```

Global flags: `--config`, `--json`, `--dry-run` (all checks run, nothing changes, the planned steps are printed), `--yes` (no confirmation). `user delete`, `bucket delete` and `bucket public` ask for `yes` unless `--yes` or `--dry-run` is given.

### Rules worth knowing

* A quota is a ZFS quota: a hard limit, writes fail when the bucket is full.
* A quota below the space already used is refused.
* Only empty buckets are deleted. The dataset must be mounted, hold nothing but `.sgwtmp` and have no snapshots (`zfs destroy` runs without `-r`).
* A user that still owns buckets cannot be deleted; change the owner of those buckets first.
* A bucket is public when its policy allows `Principal "*"` or its ACL grants the AllUsers group. `public` sets a public-read policy that keeps write access for the owner. `private` deletes the policy and resets a public ACL to private.
* VersityGW deletes the policy and the ACL when the owner changes. With `--keep-policy` (default) the policy is applied again, and a public read ACL comes back as the `public-read` canned ACL. Public write ACL grants are not restored; a warning says so.
* `admin` and `userplus` accounts can create buckets through S3 without a dataset or quota. This is not blocked; `audit` reports such buckets.

### Audit

`vgw-manager audit` only reads. Exit code: `0` clean or info only, `1` warnings, `2` critical findings.

* crit: bucket without a ZFS dataset, dataset without a quota, usage at or above `usageCritPercent`.
* warn: usage at or above `usageWarnPercent`, quota outside min/max, unmounted dataset, dataset the gateway does not list, bucket without owner or with an owner that does not exist, name rule violations, user without buckets, pool free space below `poolFreePercent`.
* info: public buckets (policy or ACL), buckets owned by the admin account, `admin`/`userplus` users, quotas adding up to more than the pool.

## API

`vgw-manager serve` starts the HTTP API on `apiListen` (default `127.0.0.1:8080`). The systemd unit [`vgw-manager-api.service`](vgw-manager-api.service) runs `vgw-manager serve`.

* `apiToken` (or `apiTokenFile`, or `VGW_API_TOKEN`): when set, every route except `/healthz` needs `Authorization: Bearer <token>`. At least 32 characters (`openssl rand -hex 32`).
* `apiAllowedNetworks`: client networks in CIDR. When set, every request, `/healthz` included, must come from one of them.
* At least one of the two must be set, and a non-loopback `apiListen` needs `apiAllowedNetworks`. The API is plain HTTP; put a TLS proxy in front for remote clients.
* Every changing endpoint accepts `?dryRun=true` and answers `{"dryRun":true,"actions":[...],"warnings":[...]}`.
* Errors: `400` invalid input or a limit, `404` not found, `409` bucket not empty or user still owns buckets.

| Method | Path | Body / query |
|--------|------|--------------|
| GET | `/healthz` | |
| GET | `/v1/buckets` | `?customer=`, `?noquota=true`, `?public=true\|false` |
| GET | `/v1/buckets/{name}` | customer, usage and access |
| POST | `/v1/buckets` | `{name, quota?, noQuota?, owner?}` |
| PUT | `/v1/buckets/{name}/quota` | `{quota}` or `{noQuota: true}` |
| POST | `/v1/buckets/{name}/owner` | `{owner, keepPolicy?}` (default true) |
| POST | `/v1/buckets/{name}/public` | `{owner?}` |
| POST | `/v1/buckets/{name}/private` | |
| DELETE | `/v1/buckets/{name}` | |
| GET | `/v1/users` | `?showSecrets=true` (secrets are `***` otherwise) |
| GET | `/v1/users/{access}` | `?showSecrets=true` |
| POST | `/v1/users` | `{access, secret?, role, userID, groupID, projectID}` |
| PATCH | `/v1/users/{access}` | `{secret}` or `{newSecret: true}`, `{role}` |
| DELETE | `/v1/users/{access}` | |
| POST | `/v1/provision` | `{access, secret?, role, userID, groupID, projectID, bucket, quota?, owner?}` |
| GET | `/v1/audit` | |

```bash
curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/v1/buckets
curl -X POST -H "Authorization: Bearer $TOKEN" -d '{"name":"acme-data","quota":"2T","owner":"alice"}' \
  "http://127.0.0.1:8080/v1/buckets?dryRun=true"
curl -X PUT -H "Authorization: Bearer $TOKEN" -d '{"quota":"3T"}' http://127.0.0.1:8080/v1/buckets/acme-data/quota
```

## License

This project is licensed under the GNU General Public License v3.0 (GPLv3). See the [LICENSE](LICENSE) file for details.

[contributors-shield]: https://img.shields.io/github/contributors/monobilisim/vgw-manager.svg?style=for-the-badge
[contributors-url]: https://github.com/monobilisim/vgw-manager/graphs/contributors
[forks-shield]: https://img.shields.io/github/forks/monobilisim/vgw-manager.svg?style=for-the-badge
[forks-url]: https://github.com/monobilisim/vgw-manager/network/members
[stars-shield]: https://img.shields.io/github/stars/monobilisim/vgw-manager.svg?style=for-the-badge
[stars-url]: https://github.com/monobilisim/vgw-manager/stargazers
[issues-shield]: https://img.shields.io/github/issues/monobilisim/vgw-manager.svg?style=for-the-badge
[issues-url]: https://github.com/monobilisim/vgw-manager/issues
[license-shield]: https://img.shields.io/github/license/monobilisim/vgw-manager.svg?style=for-the-badge
[license-url]: https://github.com/monobilisim/vgw-manager/blob/master/LICENSE
[build-shield]: https://img.shields.io/github/actions/workflow/status/monobilisim/vgw-manager/build.yml?style=for-the-badge
[build-url]: https://github.com/monobilisim/vgw-manager/actions/workflows/build.yml
