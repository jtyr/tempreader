#!/usr/bin/env bash

set -euo pipefail

if [[ $1 == 'remove' ]]; then
    systemctl disable --now tempreader.service || true
fi
