# Deploying writ

## Server (kokuzo k3s)

Runs as `writ/writ-server`, one replica, with its SQLite database on the apps
SSD pool (dataset `apps/writ` at `/srv/writ`, owned by uid 10001, the
container's user). Tailnet-only, at https://writ.tailc38f.ts.net, through a
Tailscale Ingress.

Build on kokuzo (it's x86_64-linux) from a copy of the source:

```sh
rsync -az --delete ./flake.nix ./flake.lock ./go.mod ./go.sum ./cmd ./internal kokuzo:writ-build/
ssh kokuzo bash -s <<'EOF'
cd ~/writ-build
nix build .#writ -o result-writ
nix build .#serverImage -o result-image
tag=$(basename $(readlink result-image) | cut -c1-12)   # any unique tag works
skopeo --insecure-policy copy --dest-tls-verify=false docker-archive:result-image docker://localhost:5000/writ-server:$tag
EOF
```

Then substitute the tag into `kokuzo/writ.yaml` and `sudo k3s kubectl apply -f`
it (first time), or `kubectl -n writ set image deploy/writ-server
writ-server=kokuzo.tailc38f.ts.net/writ-server:$tag`.

Agents off the tailnet (claude.ai) use https://writ-mcp.hall.ly: the
`writ-public` Service (port 8081: /mcp, the SSH relay /ssh/*, /dl/*), routed by
the cluster's locally managed "kubernetes" Cloudflare tunnel. Its routes are the
ConfigMap `default/cloudflared`; the writ rule is

```yaml
    - hostname: writ-mcp.hall.ly
      service: http://writ-public.writ.svc.cluster.local:8081
```

placed before the final 404 rule, then `kubectl -n default rollout restart
deploy/cloudflared` (a few seconds' blip for every site on that tunnel). DNS is
a proxied CNAME writ-mcp → 43a03b47-7686-4c86-a0f3-079a1b7e8b28.cfargotunnel.com.

Admin commands run on the host against the live database (SQLite handles the
two processes), as the database's owner:

```sh
sudo -u '#10001' ~/writ-build/result-writ/bin/writ-server -db /srv/writ/writ.db agent list
```

Push notifications go through Firebase project `writ-ec8df` (account
rowan@hall.ly, org hall.ly). The server reads its service account key from the
secret `writ-fcm`, made by hand and never stored elsewhere:

```sh
ssh kokuzo 'sudo k3s kubectl -n writ create secret generic writ-fcm --from-file=service-account.json=/dev/stdin' < KEY.json
```

The app's `android/app/google-services.json` is the same project's config.

## Outposts

Each machine needs `writ-server machine add NAME ADDRESS` (which prints its
outpost token) and an `outpost.json`:

```json
{
  "machine": "kokuzo",
  "server": "https://writ.tailc38f.ts.net",
  "token": "writ_outpost_...",
  "listen": "<tailnet IP>:2222",
  "address": "kokuzo.tailc38f.ts.net",
  "host_key_file": "/var/lib/writ-outpost/host_key",
  "trusted_cas": ["ssh-rsa AAAA... (the phone's CA: writ-server approver list)"],
  "user": "agent"
}
```

Only the phone's and the Mac app's CAs go in `trusted_cas`. The `writ` CLI's
key is a plain file, which any agent running as you could read. The outpost
reads its config when it starts, so restart it after a change; that ends the
commands agents are running on it.

**kokuzo** (NixOS, root on tmpfs): `nixosModules.outpost` in this flake is the
real home, once nixos-config enables `services.writ-outpost`. Until then,
`kokuzo/outpost-temporary.sh` makes the same user (uid 2222) and a transient
unit by hand; both vanish at reboot, so rerun it after one. The shell is
`["/run/current-system/sw/bin/bash", "-c"]`: not a login shell, whose profile
writes terminal-title escapes into every recording. The outpost sets PATH.
Programs that agents leave running stay in the outpost's unit, so it has
`KillMode=process`: without it, restarting the outpost kills them all.

**Windows**: copy `writ-outpost.exe` (`GOOS=windows CGO_ENABLED=0 go build
./cmd/writ-outpost`) and `outpost.json` (with `"password_file":
"C:\\ProgramData\\writ\\agent-password"`) to `~\writ-install`, then run
`windows/install.ps1` as an administrator. It makes the hidden `agent` user,
locks `C:\ProgramData\writ` to SYSTEM and Administrators, and installs the
`writ-outpost` service. Commands run in Windows PowerShell.

## Mac approver

`darwinModules.approver` in this flake, for nix-darwin:

```nix
inputs.writ.url = "github:roobscoob/writ";
# in the system's modules:
inputs.writ.darwinModules.approver
{ services.writ-approver.enable = true; }
```

It starts Writ.app at login and its helper as a root daemon. The app is compiled
with the machine's own Xcode (26 or later; see `macos/package.nix`). Then:

1. `writ-server approver pair macbook` on the server, and type the code into the
   app's panel.
2. Add the app's CA key (Copy CA Key in the same panel) to `trusted_cas` on each
   machine, and restart its outpost.

To retire it: `writ-server approver revoke macbook`, and take its key out of
`trusted_cas`.
