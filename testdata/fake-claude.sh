#!/bin/sh
# Testler için sahte Claude Code: gerçek CLI'ın giriş, durum ve /usage davranışını taklit eder.
# FAKE_LOGGED_OUT=1 ise oturum kapanmış gibi davranır.
set -e
cred="$CLAUDE_CONFIG_DIR/.credentials.json"
write_cred() { # $1 = access token
	exp=$(( $(date +%s) * 1000 + 8 * 3600 * 1000 ))
	printf '{"claudeAiOauth":{"accessToken":"%s","refreshToken":"R-%s","expiresAt":%s,"subscriptionType":"max","rateLimitTier":"default_claude_max_20x"}}' "$1" "$1" "$exp" > "$cred"
}
case "$1 $2" in
"--version ") echo "9.9.9 (Claude Code)" ;;
"auth login")
	echo "Opening browser to sign in…"
	echo "If the browser didn't open, visit:"
	printf '\033]8;;https://claude.ai/oauth/authorize?z-TEST123\007https://claude.ai/oauth/authorize?z-TEST123\033]8;;\007\n'
	printf 'Paste code here if prompted > '
	read -r code
	code=$(printf %s "$code" | tr -d '\r')
	if [ "$code" = "GECERLI-KOD#durum" ]; then
		mkdir -p "$CLAUDE_CONFIG_DIR"
		write_cred A1
		echo "Login successful."
		exit 0
	fi
	echo "OAuth error: Invalid code"
	exit 1 ;;
"auth status") printf '{"loggedIn":true,"email":"ben@ornek.com","subscriptionType":"max"}\n' ;;
"-p /usage")
	if [ "$FAKE_LOGGED_OUT" = 1 ]; then
		echo "Invalid API key · Please run /login"
		exit 1
	fi
	write_cred A2
	echo "Current session: 50% used" ;;
*) echo "beklenmeyen: $*" >&2; exit 2 ;;
esac
