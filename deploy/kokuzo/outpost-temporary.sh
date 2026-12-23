#!/usr/bin/env bash
# The kokuzo outpost until nixos-config enables services.writ-outpost
# (nixosModules.outpost): the same user and service, made by hand. Run as
# root, with the binary at /var/lib/writ-outpost/writ-outpost and the config
# at /var/lib/writ-outpost/outpost.json.
#
# kokuzo's root is tmpfs, so the user and the unit are gone after a reboot;
# /var/lib/writ-outpost and /var/lib/writ-agent persist. Run this again to
# bring them back.
set -euo pipefail
export PATH=/run/wrappers/bin:/run/current-system/sw/bin:$PATH

getent group agent >/dev/null || groupadd --gid 2222 agent
getent passwd agent >/dev/null ||
	useradd --system --uid 2222 --gid agent --home-dir /var/lib/writ-agent --create-home \
		--shell /run/current-system/sw/bin/bash --comment "writ runs agent commands as this user" agent

chmod 0700 /var/lib/writ-outpost
test -x /var/lib/writ-outpost/writ-outpost
test -f /var/lib/writ-outpost/outpost.json

systemctl stop writ-outpost 2>/dev/null || true
systemctl reset-failed writ-outpost 2>/dev/null || true
systemd-run --unit=writ-outpost --description="writ outpost (temporary, until nixos-config has it)" \
	-p Restart=always -p RestartSec=5 -p After=tailscaled.service -p KillMode=process \
	/var/lib/writ-outpost/writ-outpost -config /var/lib/writ-outpost/outpost.json
systemctl --no-pager status writ-outpost | head -5
