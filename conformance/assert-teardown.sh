#!/bin/sh
# Assert that a Compose teardown left nothing of the project behind.
#
# Usage: sh conformance/assert-teardown.sh [project] [service...]
#   project   Compose project name (default: caravan-dev)
#   service   services whose built image is named <project>-<service> (default: verify)
#
# Run it after `docker compose -p <project> -f compose.dev.yaml down -v --rmi local`.
# A resource counts as ours, and so as a leftover, when it is:
#   - a container, volume or network labelled com.docker.compose.project=<project>
#     (the label filter matches the project name exactly);
#   - an image carrying that label; or
#   - an image whose reference is exactly <project>-<service> for a listed service
#     and whose com.docker.compose.project label is absent. An image labelled with
#     another project is never ours, whatever its name (app-review-verify,
#     labelled app-review, is not reported when checking app).
# Base images Docker pulled and the build cache are not checked.
#
# It prints each leftover and exits 1; it prints one OK line and exits 0 otherwise.
# A failing docker command stops the script with a non-zero status.
set -eu

project="${1:-caravan-dev}"
[ "$#" -eq 0 ] || shift
[ "$#" -gt 0 ] || set -- verify
label="com.docker.compose.project=${project}"
left=""

note() {
    # $1 kind, $2 listing (one leftover per line)
    [ -n "$2" ] || return 0
    left="yes"
    printf '%s\n' "$2" | while IFS= read -r line; do
        printf 'LEFTOVER %s: %s\n' "$1" "$line"
    done
}

# Each listing is assigned before it is used, so a docker command that fails
# stops the script here instead of looking like "nothing left".
containers="$(docker container ls -a --filter "label=${label}" --format '{{.ID}} {{.Names}}')"
volumes="$(docker volume ls --filter "label=${label}" --format '{{.Name}}')"
networks="$(docker network ls --filter "label=${label}" --format '{{.ID}} {{.Name}}')"
by_label="$(docker image ls -a --filter "label=${label}" --format '{{.ID}} {{.Repository}}:{{.Tag}}')"

# Images named <project>-<service> that do not carry another project's label.
by_name=""
for service in "$@"; do
    listing="$(docker image ls -a --filter "reference=${project}-${service}" --format '{{.ID}} {{.Repository}}:{{.Tag}}')"
    [ -n "$listing" ] || continue
    while IFS= read -r entry; do
        id="${entry%% *}"
        owner="$(docker image inspect --format '{{index .Config.Labels "com.docker.compose.project"}}' "$id")"
        if [ -z "$owner" ] || [ "$owner" = "$project" ]; then
            by_name="${by_name}${entry}
"
        fi
    done <<EOF
$listing
EOF
done
images="$(printf '%s\n%s\n' "$by_label" "$by_name" | sort -u | sed '/^$/d')"

note container "$containers"
note volume "$volumes"
note network "$networks"
note image "$images"

if [ -n "$left" ]; then
    echo "FAIL: resources of Compose project ${project} remain after teardown" >&2
    exit 1
fi
echo "OK: no container, volume, network or image of Compose project ${project} remains"
