package workspace

const fileStagePrefix = ".shinona-io."

// resolveFile can produce an absolute final target for a symlink. Pin its
// physical parent and operate on the final component relative to that parent.
const pinFileTarget = `
case "$target" in
	"$root"|./.) cd -P "$root" || exit 2; target=. ;;
	/*)
		base=${target##*/}
		cd -P "${target%/*}" || exit 2
		target=$PWD
		` + requireWorkspacePath + `
		target=./$base ;;
esac
`

const makeFileStage = `
stage=$(mktemp -d './` + fileStagePrefix + `XXXXXXXXXX')
case "$PWD" in
	"$root") printf '%s\n' "${stage#./}" ;;
	*) printf '%s/%s\n' "${PWD#"${root%/}"/}" "${stage#./}" ;;
esac
`

const checkWritableFile = resolveFile + pinFileTarget + `
[ ! -e "$target" ] || [ -f "$target" ] || exit 2
`

const prepareFileWrite = checkWritableFile + makeFileStage

const publishFileWrite = checkWritableFile + `
stage=${root%/}/$3
[ "${stage%/*}" = "${PWD%/}" ] && [ -d "$stage" ] && [ ! -L "$stage" ] || exit 2
cat -- "$stage"/part-* > "$stage/data"
if [ -f "$target" ]; then
	chmod --reference="$target" -- "$stage/data"
fi
mv -fT -- "$stage/data" "$target"
`

const checkDownloadSize = `
size=$(stat -c %s -- "$stage/data")
[ "$size" -le "$limit" ] || exit 3
`

const splitDownload = `
split -b "$5" -a 4 -d -- "$stage/data" "$stage/part-"
printf '%s\n' "$size"
`

// Check the opened descriptor as well as the original path before reading.
// The size check precedes the read, which is also bounded if the file grows.
const stageRawFile = resolveFile + `
[ -f "$target" ] || exit 2
exec 3< "$target"
fd=/proc/$$/fd/3
target=$(realpath "$fd" && printf .) || exit 2
target=${target%??}
` + requireWorkspacePath + `
[ -f "$fd" ] || exit 2
stage=$root/$3 limit=$4
size=$(stat -Lc %s -- "$fd")
[ "$size" -le "$limit" ] || exit 3
head -c "$((limit+1))" <&3 > "$stage/data"
` + checkDownloadSize + splitDownload

// Record tar's status separately because POSIX pipelines report the status of
// their last process. Check the size first, since the cap can cause SIGPIPE.
const stageDownloadArchive = resolveFile + pinFileTarget + `
[ -d "$target" ] || [ -f "$target" ] || exit 2
stage=$root/$3 limit=$4
unset TAR_OPTIONS
(
	status=0
	tar -czf - --exclude=.git --exclude='*/.git' --exclude='` + fileStagePrefix + `??????????' -- "$target" || status=$?
	printf '%s\n' "$status" > "$stage/status"
) | head -c "$((limit+1))" > "$stage/data"
` + checkDownloadSize + `
[ "$(cat -- "$stage/status")" = 0 ] || exit 1
` + splitDownload

const createWorkspaceDirectories = `remaining=$1; set -- .; ` + resolveDirectory + `
while [ -n "$remaining" ]; do
	component=${remaining%%/*}
	case "$remaining" in
		*/*) remaining=${remaining#*/} ;;
		*) remaining= ;;
	esac
	if [ ! -e "./$component" ] && [ ! -L "./$component" ]; then
		mkdir -- "./$component" || [ -d "./$component" ] || exit 2
	fi
	cd -P "./$component" || exit 2
	target=$PWD
	` + requireWorkspacePath + `
done
`

const deleteWorkspacePath = resolveDirectory + `
target=./$2
if [ -d "$target" ] && [ ! -L "$target" ]; then
	metadata=$(find "$target" -name .git -print -quit)
	[ -z "$metadata" ] || exit 2
fi
rm -rf -- "$target"
`
