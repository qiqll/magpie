# The image every Claude account's container is made from: a plain Debian
# box with what Claude Code's environment reads (bash for SHELL, tzdata for
# TZ, a UTF-8 locale) and git. Claude Code and magpie are not in it: they
# are mounted read-only from the host's tools folder, a version each.
FROM debian:trixie-slim@sha256:1d3c811171a08a5adaa4a163fbafd96b61b87aa871bbc7aa15431ac275d3d430
ARG USER=dev
ARG UID=1000
ARG GID=1000
RUN apt-get update \
 && apt-get install -y --no-install-recommends bash ca-certificates git locales tzdata \
 && sed -i 's/^# *en_US.UTF-8/en_US.UTF-8/' /etc/locale.gen && locale-gen \
 && rm -rf /var/lib/apt/lists/* \
 && if [ "$UID" != 0 ]; then groupadd -g "$GID" "$USER" && useradd -m -u "$UID" -g "$GID" -s /bin/bash "$USER"; fi
USER $UID:$GID
