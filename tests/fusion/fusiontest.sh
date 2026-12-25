#!/bin/sh
# Static responder for the Fusion command service in tests/fusion/test.json.
# It prints a fixed marker line and the parameters it received, one per line,
# so the MCP integration suite can check what Fusion passed. No network, no
# state, nothing but sh and printf.
#
#   --ping          print "fusiontest: pong" and nothing else
#   --fail          print "fusiontest: failing" on standard output and
#                   "fusiontest: failure detail" on standard error, then exit 3
#   --name VALUE    the required "name" parameter
#   --note VALUE    the optional "note" parameter
#   $style          the optional "style" parameter, set by Fusion in the
#                   environment (its default is "plain")

name="(none)"
note="(none)"
while [ $# -gt 0 ]; do
    case "$1" in
        --ping)
            printf 'fusiontest: pong\n'
            exit 0
            ;;
        --fail)
            printf 'fusiontest: failing\n'
            printf 'fusiontest: failure detail\n' >&2
            exit 3
            ;;
        --name|--note)
            if [ $# -lt 2 ]; then
                printf 'fusiontest: %s needs a value\n' "$1" >&2
                exit 2
            fi
            if [ "$1" = "--name" ]; then name="$2"; else note="$2"; fi
            shift 2
            ;;
        *)
            printf 'fusiontest: unknown argument %s\n' "$1" >&2
            exit 2
            ;;
    esac
done

printf 'fusiontest: ok\n'
printf 'name=%s\n' "$name"
printf 'note=%s\n' "$note"
printf 'style=%s\n' "${style:-(none)}"
