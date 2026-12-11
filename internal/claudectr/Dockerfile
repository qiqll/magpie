# The image every Claude account's container is made from: a plain Debian
# box with what Claude Code's environment reads (bash for SHELL, tzdata for
# TZ, the UTF-8 locales the accounts' LANG and LC_* name) and git. Claude
# Code and magpie are not in it: they are mounted read-only from the host's
# tools folder, a version each.
FROM debian:trixie-slim@sha256:1d3c811171a08a5adaa4a163fbafd96b61b87aa871bbc7aa15431ac275d3d430
ARG USER=dev
ARG UID=1000
ARG GID=1000
# LOCALES: the locales to make, as the accounts' LANG spells them
# (magpie's Config.Locales). Each is checked against glibc's SUPPORTED list,
# which names about half of its UTF-8 locales without the codeset (vi_VN,
# ca_ES@valencia): either spelling there, as UTF-8, will do. One it doesn't
# have stops the build. The spelling given is what is made, so LANG finds it.
ARG LOCALES="en_US.UTF-8"
ARG SUPPORTED=/usr/share/i18n/SUPPORTED
RUN apt-get update \
 && apt-get install -y --no-install-recommends bash ca-certificates git locales tzdata \
 && for l in $LOCALES; do \
      bare="${l%%.*}"; case "$l" in *@*) bare="$bare@${l#*@}";; esac; \
      grep -qxF "$l UTF-8" "$SUPPORTED" || grep -qxF "$bare UTF-8" "$SUPPORTED" \
        || { echo "locale $l is not a UTF-8 locale glibc knows ($SUPPORTED)" >&2; exit 1; }; \
      echo "$l UTF-8" >> /etc/locale.gen; \
    done \
 && locale-gen \
 && rm -rf /var/lib/apt/lists/* \
 && if [ "$UID" != 0 ]; then groupadd -g "$GID" "$USER" && useradd -m -u "$UID" -g "$GID" -s /bin/bash "$USER"; fi
USER $UID:$GID
