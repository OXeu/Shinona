package workspace

import (
	"context"
	"strconv"
	"strings"

	"github.com/OXeu/shinona/internal/sandbox"
)

func (r Repository) Changes(ctx context.Context) (Changes, error) {
	result, err := r.workspace.Exec(ctx, r.ChangesCommand())
	if err != nil {
		return Changes{}, err
	}
	return r.ParseChanges(result)
}

func (r Repository) ChangesCommand() sandbox.Command {
	return r.gitInspectionCommand(sandbox.MaxFileBytes, "shinona-changes", changesScript, strconv.Itoa(sandbox.DefaultOutputLimit))
}

// Encode complete records within the status limit for POSIX read. Only a
// successful Git invocation appends the two empty-record markers.
const extractStatus = `
	(git_run ` + gitStatus + ` . && printf '\000\000') |
		LC_ALL=C od -An -v -to1 | LC_ALL=C awk -v limit="$1" '
		{
			for (i = 1; i <= NF; i++) {
				before = last
				last = $i
				if (++size > limit) continue
				if (last != "000") record = record "\\0" last
				else if (record != "") {
					print record
					record = ""
				}
			}
		}
		END {
			if (last != "000" || before != "000") exit 10
			print (size - 2 > limit ? "1" : "0")
		}'
`

// Git quotes filenames in numstat, so a blank line can signal successful
// completion. Aggregate before capture so long filenames don't limit counts.
const trackedNumstat = `
	(git_run diff --numstat --no-renames HEAD -- . && printf '\n') |
		LC_ALL=C awk -F '\t' '
		$1 ~ /^[0-9]+$/ && $2 ~ /^[0-9]+$/ { added += $1; deleted += $2 }
		{ complete = ($0 == "") }
		END {
			if (!complete) exit 10
			printf "%.0f %.0f", added, deleted
		}'
`

// The header contains the prefix, branch, status truncation flag and tracked
// totals. Each subsequent pair contains a raw Git status record and optional
// numstat counts. Rename sources occupy separate pairs with no counts.
const changesScript = `
prefix=${work_tree#*"$newline"}
prefix=${prefix%.}
prefix=${prefix%"$newline"}
branch=$(git_run symbolic-ref --quiet --short HEAD) || :
status=$(` + extractStatus + `) || exit 10

if git_run rev-parse --quiet --verify HEAD >/dev/null; then
	has_head=1
	tracked=$(` + trackedNumstat + `) || exit 10
elif [ "$?" -eq 1 ]; then
	has_head=0
	tracked=
else
	exit 10
fi

printf '%s\000%s\000%s\000%s\000' "$prefix" "$branch" "${status##*"$newline"}" "$tracked"
tab=$(printf '\t')
new_file_counts() {
	case "$1" in
	"$prefix"*) name=${1#"$prefix"} ;;
	*) return 0 ;;
	esac
	case "$name" in ''|*/) return 0 ;; esac
	if stat=$(git_run diff --no-index --numstat -- /dev/null "./$name" 2>/dev/null) || [ "$?" -eq 1 ]; then
		IFS="$tab" read -r added deleted rest <<EOF
$stat
EOF
		printf '%s %s' "$added" "$deleted"
	fi
}

source_record=0
while IFS= read -r encoded; do
	case "$encoded" in 0|1) break ;; esac
	record=$(printf '%b.' "$encoded")
	record=${record%.}
	counts=
	if [ "$source_record" -eq 1 ]; then
		source_record=0
	else
		case "$record" in [RC]?\ *|?[RC]\ *) source_record=1 ;; esac
		case "$has_head:$record" in
		0:*|1:\?\?\ *) counts=$(new_file_counts "${record#???}") ;;
		esac
	fi
	printf '%s\000%s\000' "$record" "$counts"
done <<EOF
$status
EOF
`

func (r Repository) ParseChanges(result sandbox.Result) (Changes, error) {
	fields := terminatedFields(result.Stdout)
	if result.ExitCode != 0 || len(fields) < 4 || (fields[2] != "0" && fields[2] != "1") {
		return Changes{}, ErrRepository
	}
	prefix, branch, truncated, tracked := fields[0], fields[1], fields[2], fields[3]
	additions, deletions := changeCounts(tracked)
	records := make([]string, 0, (len(fields)-4)/2)
	counts := make(map[string]string)
	for i := 4; i+1 < len(fields); i += 2 {
		record, stat := fields[i], fields[i+1]
		records = append(records, record)
		if len(record) >= 4 && stat != "" {
			counts[record[3:]] = stat
		}
	}
	entries := parseStatusEntries(records, prefix)
	for _, entry := range entries {
		added, deleted := changeCounts(counts[prefix+entry.Path])
		additions += added
		deletions += deleted
	}
	return Changes{
		Branch: branch, Entries: entries, Truncated: truncated == "1" || result.Truncated,
		Additions: additions, Deletions: deletions,
	}, nil
}

func changeCounts(stat string) (int, int) {
	added, deleted, _ := strings.Cut(stat, " ")
	a, addedErr := strconv.Atoi(added)
	d, deletedErr := strconv.Atoi(deleted)
	if addedErr != nil || deletedErr != nil {
		return 0, 0
	}
	return a, d
}
