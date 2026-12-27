FROM debian:bookworm-slim

# dbus is needed by systemctl, which the tests and the health check run.
RUN apt-get update \
	&& apt-get install -y --no-install-recommends \
		systemd \
		dbus \
		openssh-server \
		sudo \
		iproute2 \
	&& rm -rf /var/lib/apt/lists/*

COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh

# The entry point prepares a fresh server and hands over to systemd, which
# starts sshd.
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
