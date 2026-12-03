#!/bin/sh
# Run Fabled Librarian as the uid that owns the media, not as a uid of our own.
#
# A container's uid IS the host's uid — there is no translation unless
# userns-remap is on. So a media server has to run as the account that owns the
# library, or every file it touches belongs to somebody who does not exist on
# the host and the operator needs sudo to manage their own books.
#
# A chown at BUILD time does not survive a mount: a mounted directory takes the
# MOUNT's ownership. The only place the ownership of a mount can be settled is
# at runtime, here.
set -eu

PUID="${PUID:-1000}"
PGID="${PGID:-1000}"
DATA_DIR="${FL_DATA_DIR:-/var/lib/fabledlibrarian}"

# The operator forced a `user:` in their compose or stack file. That is a
# deliberate choice and it means we are not root, so there is nothing to drop
# and no way to chown anything — they are managing permissions themselves.
if [ "$(id -u)" -ne 0 ]; then
    exec "$@"
fi

if [ "$PUID" = "0" ]; then
    echo "fabledlibrarian: WARNING — PUID=0, so the server will run as root." >&2
fi

# The state directory, and ONLY the state directory.
#
# Non-recursive, and the media roots are deliberately not touched at all. They
# are rows in a database this script cannot read, they are usually shared with
# other software, and `chown -R` on a media tree is a destructive act performed
# on somebody's whole library by a container start. The scanner needs to READ
# them; that is the operator's to arrange.
mkdir -p "$DATA_DIR"
if ! chown "$PUID:$PGID" "$DATA_DIR" 2>/dev/null; then
    # NFS root-squash and read-only mounts both land here. A warning rather than
    # a refusal: if the directory is genuinely unusable the server says so in
    # its own words, and that message is more useful than this one.
    echo "fabledlibrarian: WARNING — could not chown $DATA_DIR to $PUID:$PGID." >&2
    echo "fabledlibrarian: if the server cannot write there, chown it on the host." >&2
fi

# exec, so the server is PID 1 and receives SIGTERM directly. Without it the
# shell is PID 1, does not forward signals, and every stop becomes a SIGKILL
# after the grace period — which is exactly the ungraceful shutdown main.go
# goes to some trouble to avoid.
exec gosu "$PUID:$PGID" "$@"
