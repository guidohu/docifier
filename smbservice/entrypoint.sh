#!/bin/bash
# Runs Samba for docifier's SMB scanner folders and keeps its logins in step
# with the ones docifier manages.
#
# docifier writes one line per login to $ACCOUNTS ("account:NT-hash"; the
# account is also the share name). Whenever that file changes, this script
#   - creates a system user for each new account (Samba needs one; it has no
#     home and no shell, and is marked so it is never confused with a real
#     system account),
#   - sets its Samba password hash,
#   - writes one share per account, that only that account can open,
#   - removes the accounts that are gone, closing their open connections,
# and tells smbd to reload. docifier never needs to reach this container.
set -uo pipefail

ACCOUNTS=${SMB_ACCOUNTS_FILE:-/smb/etc/accounts}
DROP=${SMB_DROP_DIR:-/smb/drop}
SHARES=/etc/samba/shares.conf
PROTOCOL=/etc/samba/protocol.conf
MARK=docifier-smb

log() { echo "smbservice: $*" >&2; }

write_protocol() {
	local min=${SMB_MIN_PROTOCOL:-SMB2_10} ntlm=${SMB_NTLM_AUTH:-ntlmv2-only}
	case "$min" in
	NT1 | SMB2_02 | SMB2_10 | SMB3 | SMB3_00 | SMB3_02 | SMB3_11) ;;
	*) log "invalid SMB_MIN_PROTOCOL=$min (use SMB2_10, SMB3, or NT1 for old scanners)"; exit 1 ;;
	esac
	case "$ntlm" in
	ntlmv2-only | mschapv2-and-ntlmv2-only | yes) ;;
	*) log "invalid SMB_NTLM_AUTH=$ntlm (use ntlmv2-only, or yes for old scanners)"; exit 1 ;;
	esac
	if [ "$min" = NT1 ]; then
		log "WARNING: SMB1 (NT1) is allowed. It is insecure; use it only for scanners that can't do anything newer, on a trusted network."
	fi
	if [ "$ntlm" = yes ]; then
		log "WARNING: NTLMv1 logins are allowed. They are insecure; use only for scanners that need them."
	fi
	printf '\tserver min protocol = %s\n\tntlm auth = %s\n' "$min" "$ntlm" >"$PROTOCOL"
}

# current_hash prints the NT hash Samba has for an account, if any.
current_hash() {
	pdbedit -L -w -u "$1" 2>/dev/null | cut -d: -f4
}

sync_accounts() {
	declare -A want=()
	if [ -r "$ACCOUNTS" ]; then
		while IFS=: read -r name hash _; do
			[[ -z "$name" || "$name" == \#* ]] && continue
			if [[ ! "$name" =~ ^[a-z][a-z0-9-]{0,31}$ || ! "$hash" =~ ^[0-9A-Fa-f]{32}$ ]]; then
				log "skipping a malformed line in $ACCOUNTS"
				continue
			fi
			want[$name]=${hash^^}
		done <"$ACCOUNTS"
	fi

	# Accounts that are gone: only ones this script created.
	while IFS=: read -r name _ _ _ gecos _; do
		[ "$gecos" = "$MARK" ] || continue
		if [ -z "${want[$name]+x}" ]; then
			smbcontrol smbd close-share "$name" >/dev/null 2>&1
			pdbedit -x -u "$name" >/dev/null 2>&1
			userdel "$name" >/dev/null 2>&1
			log "removed login $name"
		fi
	done < <(getent passwd)

	local import shares changed=0
	import=$(mktemp)
	shares=$(mktemp)
	for name in $(printf '%s\n' "${!want[@]}" | sort); do
		if ! getent passwd "$name" >/dev/null; then
			if ! useradd --no-create-home --no-user-group --gid docifier --shell /usr/sbin/nologin --comment "$MARK" "$name"; then
				log "could not create login $name"
				continue
			fi
			log "added login $name"
		elif [ "$(getent passwd "$name" | cut -d: -f5)" != "$MARK" ]; then
			log "skipping login $name: a system account of that name exists"
			continue
		fi
		if [ "$(current_hash "$name")" != "${want[$name]}" ]; then
			# New, or a new password: replace the Samba entry.
			pdbedit -x -u "$name" >/dev/null 2>&1
			printf '%s:%s:%s:%s:[U          ]:LCT-%08X:\n' "$name" "$(id -u "$name")" \
				XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX "${want[$name]}" "$(date +%s)" >>"$import"
			changed=1
		fi
		if [ -d "$DROP/$name" ]; then
			printf '[%s]\n\tpath = %s/%s\n\tvalid users = %s\n\n' "$name" "$DROP" "$name" "$name" >>"$shares"
		else
			log "no folder $DROP/$name yet for login $name; its share is added once it exists"
		fi
	done
	if [ "$changed" = 1 ]; then
		if pdbedit -i "smbpasswd:$import" -e tdbsam >/dev/null 2>&1; then
			log "passwords updated"
		else
			log "could not set the passwords"
		fi
	fi
	rm -f "$import"
	chmod 644 "$shares"
	mv "$shares" "$SHARES"
	smbcontrol smbd reload-config >/dev/null 2>&1
	return 0
}

write_protocol
: >"$SHARES"
mkdir -p /var/log/samba /run/samba

# State to compare against: the accounts file and the share folders (a share
# is only added once docifier has created its folder).
state() {
	{
		sha256sum "$ACCOUNTS" 2>/dev/null
		ls -1 "$DROP" 2>/dev/null
	} | sha256sum | cut -d' ' -f1
}

last=$(state)
sync_accounts

smbd --foreground --no-process-group --debug-stdout &
SMBD=$!
trap 'kill -TERM "$SMBD" 2>/dev/null; wait "$SMBD"; exit 0' TERM INT

while kill -0 "$SMBD" 2>/dev/null; do
	sleep 2 &
	wait $!
	cur=$(state)
	if [ "$cur" != "$last" ]; then
		sync_accounts
		last=$cur
	fi
done
wait "$SMBD"
exit $?
