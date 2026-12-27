#!/bin/sh
# Runs before sshd: prepares a fresh server on every start and hands over to
# systemd, which runs as PID 1 and starts sshd.
set -eu

# Generate fresh host keys on the first start of a container only. The keys
# live on the container's file system, so a restart is a reboot with the
# same keys, while down followed by up builds a fresh server with new keys.
# The image already carries the keys from the package installation, so they
# are removed before they are generated again.
if [ ! -f /var/lib/habapa-e2e/host-keys-generated ]; then
	rm -f /etc/ssh/ssh_host_*
	ssh-keygen -A
	mkdir -p /var/lib/habapa-e2e
	touch /var/lib/habapa-e2e/host-keys-generated
fi

# Root signs in with the test key and never with a password.
mkdir -p /run/sshd /root/.ssh /etc/ssh/sshd_config.d
chmod 700 /root/.ssh
printf '%s\n' "$E2E_SSH_PUBKEY" > /root/.ssh/authorized_keys
chmod 600 /root/.ssh/authorized_keys
printf 'PermitRootLogin prohibit-password\n' > /etc/ssh/sshd_config.d/root.conf

exec /lib/systemd/systemd
