#!/usr/bin/env bash

set -euo pipefail

systemctl daemon-reload

# Enable and start the service on the first installation, restart it on
# upgrades.
if [[ $1 == 'configure' && -z ${2:-} ]]; then
    systemctl enable --now tempreader.service
else
    systemctl try-restart tempreader.service
fi
