# Read by the `zsh -c` shells agy opens for a worker on a non-default account
# (bin/fm-spawn.sh sets ZDOTDIR here; bin/fm-worker-account-lib.sh says why).
# Drops firstmate's SSH marker so worker commands do not look like an SSH
# session, then restores the usual zsh startup files.
[ "${SSH_CONNECTION-}" != fm-file-token ] || unset SSH_CONNECTION
if [ -n "${FM_AGY_ZDOTDIR-}" ]; then ZDOTDIR=$FM_AGY_ZDOTDIR; else unset ZDOTDIR; fi
unset FM_AGY_ZDOTDIR
[ ! -r "${ZDOTDIR:-$HOME}/.zshenv" ] || . "${ZDOTDIR:-$HOME}/.zshenv"
