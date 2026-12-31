# Fixed script passed to bash by the gateway manager. The package arrives
# through standard input. No browser-provided shell text is evaluated.
set -eu
export PATH=/usr/bin:/bin LC_ALL=C
umask 077
unit=new-api-cpr.service
base="$HOME/.local/lib/new-api-cpr"
units="$HOME/.config/systemd/user"
runtime="/run/user/$(id -u)/new-api-cpr"
export XDG_RUNTIME_DIR="/run/user/$(id -u)"
result() { printf 'RESULT %s\n' "$1"; exit 0; }
[[ $(id -u) != 0 && $(uname -sm) == "Linux x86_64" ]] || result preflight_failed
systemctl --user show-environment >/dev/null || result preflight_failed
if [[ $1 == status || $1 == stack-snapshot ]]; then
    # Only the complete absence of our files AND a missing user unit
    # means this registration can be skipped. A partial install is an error.
    if [[ ! -e "$units/$unit" && ! -L "$units/$unit" && ! -e "$base/cpr-transfer" &&
          ! -L "$base/cpr-transfer" && ! -e "$base/version" && ! -L "$base/version" &&
          ! -e "$base/.stack-current" && ! -L "$base/.stack-current" ]]; then
        if [[ -e "$base/.upload-lock" ]]; then
            exec 9<"$base/.upload-lock"
            flock -n 9 || result busy
        fi
        if systemctl --user is-active --quiet new-api-cpr-install.service; then result busy; fi
        load=$(systemctl --user show "$unit" -p LoadState --value) || :
        [[ $load == not-found ]] || result preflight_failed
        if [[ $1 == stack-snapshot ]]; then result missing; fi
        echo 'STATE missing'
    elif [[ $1 == status ]]; then
        for path in "$units/$unit" "$base/cpr-transfer" "$base/version"; do
            [[ -f "$path" && ! -L "$path" ]] || result preflight_failed
        done
        grep -Fxq '# Managed by New API CPR' "$units/$unit" || result preflight_failed
        [[ $(systemctl --user show "$unit" -p FragmentPath --value) == "$units/$unit" ]] || result preflight_failed
        state=$(systemctl --user show "$unit" -p ActiveState --value)
        pid=$(systemctl --user show "$unit" -p MainPID --value)
        sha=$(sha256sum "$base/cpr-transfer" | cut -d' ' -f1)
        if [[ $state == active && ( $pid == 0 || $(sha256sum "/proc/$pid/exe" | cut -d' ' -f1) != "$sha" ) ]]; then
            state=failed
        fi
        printf 'STATE %s\n' "$state"
        printf 'SHA %s\n' "$sha"
        printf 'VERSION %s\n' "$(head -c 64 "$base/version")"
        if [[ $pid != 0 && -r "$runtime/status" ]]; then
            if [[ -r "$runtime/epoch" ]]; then printf 'EPOCH %s\n' "$(<"$runtime/epoch")"; fi
            sample=
            if [[ -r "$runtime/status-v2" ]]; then
                sample=$(head -c 1024 "$runtime/status-v2")
            fi
            if [[ $sample != "$pid "* ]]; then
                sample=$(head -c 1024 "$runtime/status")
            fi
            printf 'METRICS %s %s\n' "$pid" "$sample"
        fi
    fi
fi
if [[ $1 == status ]]; then
    if [[ -f "$base/events" ]]; then
        tail -c 8192 "$base/events" | tail -n 80 | grep -E '^EVENT [0-9]{1,12} (ready|draining|stopped|cache_cleared|deploy|update|configure|success|rolled_back|rollback_failed|failed)$' || :
    fi
    exit 0
fi

case $1 in
    deploy|update|configure|clear|stack-snapshot|stack-apply|stack-restore) ;;
    *) result preflight_failed ;;
esac
[[ -r /etc/cpr-transfer/transfer.json ]] || result preflight_failed
[[ $(loginctl show-user "$(id -u)" -p Linger --value) == yes ]] || result preflight_failed
for required in systemd-run sha256sum flock mktemp; do
    command -v "$required" >/dev/null || result preflight_failed
done
mkdir -p "$base" "$units"
cd "$base"
exec 9>.upload-lock
flock -n 9 || result busy
if systemctl --user is-active --quiet new-api-cpr-install.service; then result busy; fi
if [[ $1 == configure || $1 == clear ]]; then
    # The SSH alias and the mTLS profile must identify the same live process.
    IFS= read -r epoch
    [[ $epoch =~ ^[0-9a-f]{32}$ && -r "$runtime/epoch" && $(<"$runtime/epoch") == "$epoch" ]] || result preflight_failed
    [[ -f "$units/$unit" && ! -L "$units/$unit" && -f cpr-transfer && ! -L cpr-transfer ]] || result preflight_failed
    grep -Fxq '# Managed by New API CPR' "$units/$unit" || result preflight_failed
    [[ $(systemctl --user show "$unit" -p FragmentPath --value) == "$units/$unit" ]] || result preflight_failed
    pid=$(systemctl --user show "$unit" -p MainPID --value)
    [[ $pid != 0 && $(systemctl --user show "$unit" -p ActiveState --value) == active ]] || result preflight_failed
    [[ $(sha256sum "/proc/$pid/exe" | cut -d' ' -f1) == $(sha256sum cpr-transfer | cut -d' ' -f1) ]] || result preflight_failed
    if [[ $1 == clear ]]; then
        rm -f "$runtime/cleared"
        systemctl --user kill "$unit" --signal=SIGUSR1 --kill-who=main || result failed
        for i in {1..20}; do
            if [[ -f "$runtime/cleared" && $(<"$runtime/epoch") == "$epoch" ]]; then result success; fi
            sleep 0.1
        done
        result failed
    fi
fi
stage=$(mktemp -d "$base/.stage.XXXXXXXX")
trap 'rm -f -- "$stage/cpr-transfer" "$stage/version" "$stage/apply" "$stage/result" "$stage/transport" "$stage/ticket"; rmdir "$stage" || :' EXIT
IFS= read -r digest
if [[ $1 == configure ]]; then
    [[ $digest =~ ^[0-9a-f]{64}$ && $(sha256sum cpr-transfer | cut -d' ' -f1) == "$digest" ]] || result preflight_failed
    cat > "$stage/transport"
else
    IFS= read -r version
    [[ $digest =~ ^[0-9a-f]{64}$ && $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-+][a-zA-Z0-9.-]+)?$ ]] || result preflight_failed
    if [[ $1 == stack-* ]]; then
        IFS= read -r ticket
        [[ $ticket =~ ^[0-9a-f]{32}$ ]] || result preflight_failed
        printf '%s\n' "$ticket" > "$stage/ticket"
        if [[ $1 != stack-snapshot ]]; then
            IFS= read -r expected
            [[ $expected =~ ^[0-9a-f]{64}$ ]] || result preflight_failed
            printf '%s\n' "$expected" >> "$stage/ticket"
        fi
    fi
    if [[ $1 != stack-snapshot && $1 != stack-restore ]]; then
        cat > "$stage/cpr-transfer"
        [[ $(sha256sum "$stage/cpr-transfer" | cut -d' ' -f1) == "$digest" ]] || result failed
        chmod 700 "$stage/cpr-transfer"
    fi
    printf '%s' "$version" > "$stage/version"
fi
cat > "$stage/apply" <<'APPLY'
set -euo pipefail
export PATH=/usr/bin:/bin LC_ALL=C
umask 077
stage=$1
action=$2
digest=$3
base="$HOME/.local/lib/new-api-cpr"
unit=new-api-cpr.service
file="$HOME/.config/systemd/user/$unit"
runtime="/run/user/$(id -u)/new-api-cpr"
cd "$base"
exec 8>.install-lock
flock -n 8 || { echo busy > "$stage/result"; exit 0; }
record() { printf 'EVENT %s %s\n' "$(date +%s)" "$1" >> events; }
finish() { record "$1"; printf '%s\n' "$1" > "$stage/result"; exit 0; }
ready() {
    for i in {1..12}; do
        pid=$(systemctl --user show "$unit" -p MainPID --value) || return 1
        if [[ $pid != 0 && -r "$runtime/status" ]] && grep -q "^$pid " "$runtime/status" &&
           [[ $(sha256sum "/proc/$pid/exe" | cut -d' ' -f1) == "$1" ]] &&
           systemctl --user is-active --quiet "$unit"; then return 0; fi
        sleep 1
    done
    return 1
}
if [[ $action == configure ]]; then
    [[ ! -L transport.json ]] || exit 1
    if [[ -f transport.json ]]; then cp -p transport.json "$stage/previous"; fi
    record configure
    mv -f "$stage/transport" transport.json
    if systemctl --user restart "$unit" && ready "$digest"; then finish success; fi
    if [[ -f "$stage/previous" ]]; then
        mv -f "$stage/previous" transport.json
    else
        rm -f transport.json
    fi
    if systemctl --user restart "$unit" && ready "$digest"; then finish rolled_back; fi
    finish rollback_failed
fi
# Do not claim an existing service or an unrecognised binary.
if [[ $action != deploy ]]; then
    [[ -f "$file" && ! -L "$file" && -f cpr-transfer && ! -L cpr-transfer && -f version && ! -L version ]] || exit 1
    grep -Fxq '# Managed by New API CPR' "$file" || exit 1
    [[ $(systemctl --user show "$unit" -p FragmentPath --value) == "$file" ]] || exit 1
    old=$(sha256sum cpr-transfer | cut -d' ' -f1)
    if [[ $action == update ]]; then
        cp -p cpr-transfer "$stage/old"
        cp -p version "$stage/old-version"
        cp -p "$file" "$stage/old-unit"
    fi
else
    [[ ! -e "$file" && ! -L "$file" && ! -e cpr-transfer && ! -L cpr-transfer && ! -e version ]] || exit 1
    # Some systemctl versions return non-zero for an absent unit.
    load=$(systemctl --user show "$unit" -p LoadState --value) || :
    [[ $load == not-found ]] || exit 1
fi
cat > "$stage/unit" <<'UNIT'
# Managed by New API CPR
[Unit]
Description=New API CPR private transport
After=network.target

[Service]
Type=exec
WorkingDirectory=%h/.local/lib/new-api-cpr
ExecStart=%h/.local/lib/new-api-cpr/cpr-transfer --config /etc/cpr-transfer/transfer.json
RuntimeDirectory=new-api-cpr
RuntimeDirectoryMode=0700
Restart=on-failure
RestartSec=15
TimeoutStartSec=15
TimeoutStopSec=120
UMask=0077
NoNewPrivileges=true
CPUQuota=100%
MemoryMax=512M
MemorySwapMax=0
TasksMax=96
LimitCORE=0

[Install]
WantedBy=default.target
UNIT
# A disconnected client can leave this job running under the user manager.
# Keep its original image and unit outside the disposable upload directory.
checksum() { sha256sum "$1" | cut -d' ' -f1; }
backup=
stack_state() {
    [[ $2 =~ ^[0-9a-f]{32}$ ]] || return 1
    if [[ $1 == applied || $1 == restored ]]; then
        sync cpr-transfer version "$file" . "${file%/*}" || return 1
    fi
    printf '%s %s\n' "$1" "$2" > "$stage/state" &&
    mv -f "$stage/state" "$backup/state" &&
    sync "$backup/state" "$backup"
}
stack_epoch() {
    local epoch
    [[ -r "$runtime/epoch" ]] || return 1
    epoch=$(<"$runtime/epoch")
    [[ $epoch =~ ^[0-9a-f]{32}$ ]] || return 1
    printf '%s' "$epoch"
}
confirm_restore() {
    [[ -n $backup ]] || return 0
    [[ $(checksum "$file") == "$fragment" && $(checksum version) == "$label" ]] &&
    stack_state restored "$(stack_epoch)"
}
if [[ $action == stack-* ]]; then
    command -v sync >/dev/null || exit 1
    ticket=$(head -n 1 "$stage/ticket")
    backup=.stack-$ticket
    current=
    [[ ! -L .stack-current ]] || exit 1
    if [[ -e .stack-current ]]; then
        current=$(<.stack-current)
        [[ $current =~ ^[0-9a-f]{32}$ && ! -L .stack-$current ]] || exit 1
    fi
    unit_sha=$(checksum "$file")
    version_sha=$(checksum version)
    target_unit=$(checksum "$stage/unit")
    target_version=$(checksum "$stage/version")
    config_sha=$(checksum "/etc/cpr-transfer/transfer.json")
    policy_sha=absent
    [[ ! -L transport.json ]] || exit 1
    if [[ -e transport.json ]]; then
        [[ -f transport.json ]] || exit 1
        policy_sha=$(checksum transport.json)
    fi
    if [[ $action == stack-snapshot ]]; then
        ready "$old" || exit 1
        epoch=$(stack_epoch)
        previous=$(<version)
        [[ ${#previous} -le 64 && $previous =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-+][a-zA-Z0-9.-]+)?$ ]] || exit 1
        if [[ -n $current ]]; then
            read -r prior _ < ".stack-$current/state"
            [[ $prior == saved || $prior == applied || $prior == restored ]] || exit 1
        fi
        mkdir "$backup"
        discard_partial_snapshot() {
            if [[ ! -e .stack-current || $(<.stack-current) != "$ticket" ]]; then
                rm -f -- "$backup/"{image,version,unit,manifest,state}
                rmdir "$backup" || :
            fi
        }
        trap discard_partial_snapshot EXIT
        cp -p cpr-transfer "$backup/image"
        cp -p version "$backup/version"
        cp -p "$file" "$backup/unit"
        [[ $(checksum "$backup/image") == "$old" && $(checksum "$backup/unit") == "$unit_sha" &&
           $(checksum "$backup/version") == "$version_sha" ]] || exit 1
        printf '%s %s %s %s %s %s %s %s %s\n' "$ticket" "$digest" "$target_version" "$target_unit" "$old" "$version_sha" "$unit_sha" "$config_sha" "$policy_sha" > "$backup/manifest"
        sync "$backup/"{image,version,unit,manifest}
        stack_state saved "$epoch"
        printf '%s' "$ticket" > "$stage/current"
        mv -f "$stage/current" .stack-current
        sync .stack-current .
        trap - EXIT
        # Only one coordinated upgrade can own the rollback slot.
        if [[ -n $current ]]; then
            rm -f -- ".stack-$current/"{image,version,unit,manifest,state}
            rmdir ".stack-$current" || :
        fi
        printf 'saved %s %s %s %s %s\n' "$previous" "$old" "$unit_sha" "$epoch" "$(checksum "$backup/manifest")" > "$stage/result"
        exit 0
    fi
    [[ $current == "$ticket" ]] || exit 1
    for name in image version unit state manifest; do
        [[ -f "$backup/$name" && ! -L "$backup/$name" ]] || exit 1
    done
    [[ $(checksum "$backup/manifest") == "$(tail -n 1 "$stage/ticket")" ]] || exit 1
    read -r id image next service original label fragment config policy < "$backup/manifest"
    [[ $id == "$ticket" && $image == "$digest" && $next == "$target_version" && $service == "$target_unit" &&
       $config == "$config_sha" && $policy == "$policy_sha" &&
       $original == "$(checksum "$backup/image")" && $label == "$(checksum "$backup/version")" &&
       $fragment == "$(checksum "$backup/unit")" ]] || exit 1
    read -r phase epoch < "$backup/state"
    same_old() { [[ $old == "$original" && $version_sha == "$label" && $unit_sha == "$fragment" ]]; }
    same_new() { [[ $old == "$digest" && $version_sha == "$next" && $unit_sha == "$service" ]]; }
    if [[ $action == stack-apply ]]; then
        if [[ $phase == applied ]]; then
            same_new && ready "$digest" && [[ $(stack_epoch) == "$epoch" ]] || exit 1
            finish success
        fi
        [[ $phase == saved ]] && same_old && ready "$old" && [[ $(stack_epoch) == "$epoch" ]] || exit 1
        if same_new; then stack_state applied "$epoch"; finish success; fi
        stack_state applying "$epoch"
    else
        # Mark even an untouched gateway restored, fencing a delayed apply.
        if same_old && ready "$original"; then
            stack_state restored "$(stack_epoch)"
            finish rolled_back
        fi
        case $phase in
            applied)
                same_new || exit 1
                if systemctl --user is-active --quiet "$unit"; then
                    [[ $(stack_epoch) == "$epoch" ]] || exit 1
                fi ;;
            applying|restoring)
                # Interruption between atomic renames may leave a mix of
                # these two revisions only. Do not overwrite a third one.
                [[ ( $old == "$original" || $old == "$digest" ) &&
                   ( $version_sha == "$label" || $version_sha == "$next" ) &&
                   ( $unit_sha == "$fragment" || $unit_sha == "$service" ) ]] || exit 1 ;;
            *) exit 1 ;;
        esac
        stack_state restoring "$epoch"
    fi
    cp -p "$backup/image" "$stage/old"
    cp -p "$backup/version" "$stage/old-version"
    cp -p "$backup/unit" "$stage/old-unit"
    old=$original
    action=update
fi
if [[ -f events ]]; then
    tail -n 80 events > "$stage/recent"
    mv -f "$stage/recent" events
fi
record "$action"
candidate=0
recover() {
    trap - EXIT
    set +e
    # Only the newly started, unready candidate may be stopped immediately.
    # The previous service always gets its ordinary graceful drain window.
    if [[ $candidate == 1 ]]; then
        systemctl --user kill "$unit" --signal=SIGKILL --kill-who=main
    fi
    systemctl --user stop "$unit"
    if [[ $action == update ]]; then
        mv -f "$stage/old" cpr-transfer &&
        mv -f "$stage/old-version" version &&
        mv -f "$stage/old-unit" "$file" &&
        systemctl --user daemon-reload &&
        systemctl --user start "$unit" &&
        ready "$old" &&
        confirm_restore &&
        finish rolled_back
        finish rollback_failed
    fi
    systemctl --user disable "$unit"
    rm -f "$file" cpr-transfer version
    systemctl --user daemon-reload
    finish failed
}
if [[ $2 == stack-restore ]]; then recover; fi
trap recover EXIT
mv -f "$stage/cpr-transfer" cpr-transfer
mv -f "$stage/version" version
mv -f "$stage/unit" "$file"
systemctl --user daemon-reload
if [[ $action == deploy ]]; then systemctl --user enable "$unit"; fi
systemctl --user restart "$unit"
candidate=1
ready "$digest"
if [[ $2 == stack-apply ]]; then
    [[ $(checksum "$file") == "$service" && $(checksum version) == "$next" ]]
    epoch=$(stack_epoch)
    stack_state applied "$epoch"
fi
trap - EXIT
rm -f "$stage/old" "$stage/old-version" "$stage/old-unit"
finish success
APPLY
# The user manager owns activation and recovery even if the SSH client exits.
trap - EXIT
systemd-run --user --wait --collect --quiet --unit=new-api-cpr-install.service \
    --property=RuntimeMaxSec=420 /bin/bash "$stage/apply" "$stage" "$1" "$digest" >/dev/null || :
outcome=preflight_failed
if [[ -f "$stage/result" ]]; then read -r outcome < "$stage/result"; fi
if [[ $outcome != rollback_failed ]]; then
    rm -f -- "$stage/"{cpr-transfer,version,apply,result,old,old-version,old-unit,unit,recent,transport,previous,ticket,state,current}
    rmdir "$stage" || :
fi
result "$outcome"
