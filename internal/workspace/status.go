package workspace

import (
	"fmt"
	"strings"
)

// POSIX awk cannot read NUL-delimited input. Octal tokens preserve arbitrary
// path bytes, and the escaped records can be decoded by POSIX printf %b.
// With a byte limit, emit complete records and a truncation flag. With a target
// path, scan the full stream and emit its record and any rename or copy source.
// Two trailing NULs confirm that Git finished successfully before we use output.
const statusRecordsScript = `
status_records() {
	limit=$1 target=$2
	shift 2
	( "$@" && printf '\000\000' ) | LC_ALL=C od -An -v -to1 |
		LC_ALL=C awk -v limit="$limit" -v target="$target" '
	function emit(record, j) {
		for (j = 1; j <= length(record); j += 3) printf "\\0%s", substr(record, j, 3)
		print ""
	}
	function consume(record) {
		if (target == "") {
			emit(record)
		} else if (has_source) {
			if (selected) {
				emit(previous)
				emit(record)
			}
			has_source = 0
		} else {
			selected = substr(record, 10) == target
			has_source = substr(record, 1, 6) ~ /^(103|122)|(...)(103|122)$/
			if (has_source) previous = record
			else if (selected) emit(record)
		}
	}
	{
		for (i = 1; i <= NF; i++) {
			before = last
			last = $i
			if (++size > limit && limit > 0) continue
			if (last != "000") record = record last
			else if (record != "") {
				consume(record)
				record = ""
			}
		}
	}
	END {
		if (last != "000" || before != "000" || has_source) exit 10
		if (limit > 0) print (size - 2 > limit ? "1" : "0")
	}'
}
`

func statusPathKey(name string) string {
	var key strings.Builder
	key.Grow(3 * len(name))
	for i := 0; i < len(name); i++ {
		_, _ = fmt.Fprintf(&key, "%03o", name[i])
	}
	return key.String()
}
