# The image every Claude account's container is made from: a plain Debian
# box with what Claude Code's environment reads (bash for SHELL, tzdata for
# TZ, the UTF-8 locales the accounts' LANG and LC_* name) and git. Claude
# Code and magpie are not in it: they are mounted read-only from the host's
# tools folder, a version each.
FROM debian:trixie-slim@sha256:1d3c811171a08a5adaa4a163fbafd96b61b87aa871bbc7aa15431ac275d3d430
ARG USER=dev
ARG UID=1000
ARG GID=1000
# LOCALES: the locales to make, by their names in glibc's SUPPORTED list
# (magpie's Config.Locales); one glibc doesn't know stops the build
ARG LOCALES="en_US.UTF-8"
RUN apt-get update \
 && apt-get install -y --no-install-recommends bash ca-certificates git locales tzdata \
 && for l in $LOCALES; do \
      grep -qxF "$l UTF-8" /usr/share/i18n/SUPPORTED || { echo "locale $l is not one glibc knows (/usr/share/i18n/SUPPORTED)" >&2; exit 1; }; \
      echo "$l UTF-8" >> /etc/locale.gen; \
    done \
 && locale-gen \
 && rm -rf /var/lib/apt/lists/* \
 && if [ "$UID" != 0 ]; then groupadd -g "$GID" "$USER" && useradd -m -u "$UID" -g "$GID" -s /bin/bash "$USER"; fi
USER $UID:$GID
