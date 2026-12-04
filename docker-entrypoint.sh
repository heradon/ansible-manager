#!/bin/sh
set -eu

CONFIG="${AM_CONFIG:-/opt/ansible-manager/config.yaml}"
DATA_DIR="${AM_DATA_DIR:-/opt/ansible-manager/data}"

# A fresh named volume is initialized from the image and is already owned by
# the container user. Bind mounts must be prepared by the operator:
#   chown -R 1000:1000 ./data
mkdir -p "$DATA_DIR/home/.ssh"
chmod 700 "$DATA_DIR" "$DATA_DIR/home" "$DATA_DIR/home/.ssh"

exec /opt/ansible-manager/ansible-manager --config "$CONFIG" "$@"
