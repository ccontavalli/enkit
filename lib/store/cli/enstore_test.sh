#!/bin/bash

set -euo pipefail

function fail() {
  echo -- "$@" >&2
  exit 1
}

found_enstore="$(find . -name "enstore" -type f -executable | head -n 1)"
cli="./lib/store/cli/enstore_/enstore"
if [ ! -f "$cli" ]; then
  cli="$found_enstore"
fi
if [ -z "$cli" ] || [ ! -x "$cli" ]; then
  fail "could not find enstore binary"
fi
config_cli=("$cli" config)

srcdir=$(mktemp -d -t enstore-src-XXXXXXXX)
dstdir=$(mktemp -d -t enstore-dst-XXXXXXXX)
convdir=$(mktemp -d -t enstore-conv-XXXXXXXX)
blobsrc=$(mktemp -d -t enstore-blob-src-XXXXXXXX)
blobdst=$(mktemp -d -t enstore-blob-dst-XXXXXXXX)
blobrestore=$(mktemp -d -t enstore-blob-restore-XXXXXXXX)
blobarchive=$(mktemp -d -t enstore-blob-archive-XXXXXXXX)
trap 'rm -rf "$srcdir" "$dstdir" "$convdir" "$blobsrc" "$blobdst" "$blobrestore" "$blobarchive"' EXIT

src_flags=(
  "--src-config-store=directory:json"
  "--src-config-store-directory-path=$srcdir"
  "--src-app=app"
  "--src-namespace=ns1"
)

# put via stdin
printf '{"a": 1, "msg": "hello"}\n' | "${config_cli[@]}" put key1 "${src_flags[@]}" || fail "put failed"
printf '{"a": 2, "msg": "child"}\n' | "${config_cli[@]}" put key2 "${src_flags[@]}" \
  --src-namespace=child || fail "child put failed"

# get to file
outjson="$srcdir/out.json"
"${config_cli[@]}" get key1 "${src_flags[@]}" --output "$outjson" || fail "get failed"

grep '"a"' "$outjson" >/dev/null || fail "get output missing key"

# list
list_out=$("${config_cli[@]}" list "${src_flags[@]}")
echo "$list_out" | grep "key1" >/dev/null || fail "list missing key"

# find
find_out=$("${config_cli[@]}" find "key*" "${src_flags[@]}")
echo "$find_out" | grep "ns1/key1" >/dev/null || fail "find missing key"

# grep
"${config_cli[@]}" grep -q '"msg"' "${src_flags[@]}" || fail "grep -q failed"
grep_out=$("${config_cli[@]}" grep -l '"msg"' "${src_flags[@]}")
echo "$grep_out" | grep "ns1/key1" >/dev/null || fail "grep -l missing key"

# backup
backup="$srcdir/backup.jsonl"
"${config_cli[@]}" backup "${src_flags[@]}" --recursive --output "$backup" || fail "backup failed"

# restore into another store
"${config_cli[@]}" restore \
  --dst-config-store=directory:json \
  --dst-config-store-directory-path="$dstdir" \
  --dst-app=app \
  --input "$backup" || fail "restore failed"

"${config_cli[@]}" get key1 \
  --src-config-store=directory:json \
  --src-config-store-directory-path="$dstdir" \
  --src-app=app \
  --src-namespace=ns1 \
  --output - >/dev/null || fail "restore get failed"

"${config_cli[@]}" get key2 \
  --src-config-store=directory:json \
  --src-config-store-directory-path="$dstdir" \
  --src-app=app \
  --src-namespace=ns1 \
  --src-namespace=child \
  --output - >/dev/null || fail "recursive restore get failed"

# convert into another namespace
"${config_cli[@]}" convert \
  --src-config-store=directory:json \
  --src-config-store-directory-path="$srcdir" \
  --src-app=app \
  --src-namespace=ns1 \
  --dst-config-store=directory:json \
  --dst-config-store-directory-path="$convdir" \
  --dst-app=app \
  --dst-namespace=copy \
  --recursive || fail "convert failed"

"${config_cli[@]}" get key1 \
  --src-config-store=directory:json \
  --src-config-store-directory-path="$convdir" \
  --src-app=app \
  --src-namespace=copy \
  --output - >/dev/null || fail "convert get failed"

"${config_cli[@]}" get key2 \
  --src-config-store=directory:json \
  --src-config-store-directory-path="$convdir" \
  --src-app=app \
  --src-namespace=copy \
  --src-namespace=child \
  --output - >/dev/null || fail "recursive convert get failed"

blob_src_flags=(
  "--src-app=photos"
  "--src-namespace=originals"
  "--src-blob-selfserve-payload-config-store-directory-path=$blobsrc"
)
blob_dst_flags=(
  "--dst-app=photos"
  "--dst-namespace=copied"
  "--dst-blob-selfserve-payload-config-store-directory-path=$blobdst"
)

printf 'first blob\n' | "$cli" blob put one \
  --dst-app=photos \
  --dst-namespace=originals \
  --dst-blob-selfserve-payload-config-store-directory-path="$blobsrc" ||
  fail "blob put one failed"
printf 'second blob\n' | "$cli" blob put two \
  --dst-app=photos \
  --dst-namespace=originals \
  --dst-blob-selfserve-payload-config-store-directory-path="$blobsrc" ||
  fail "blob put two failed"

printf 'one\ntwo\n' | "$cli" blob copy \
  --input=- \
  --jobs=2 \
  --no-progress \
  "${blob_src_flags[@]}" \
  "${blob_dst_flags[@]}" ||
  fail "bulk blob copy failed"

copied=$("$cli" blob list \
  --src-app=photos \
  --src-namespace=copied \
  --src-blob-selfserve-payload-config-store-directory-path="$blobdst")
echo "$copied" | grep '^one$' >/dev/null || fail "copied blob one missing"
echo "$copied" | grep '^two$' >/dev/null || fail "copied blob two missing"

blob_backup="$blobarchive/backup.tar"
"$cli" blob backup \
  --output="$blob_backup" \
  --no-progress \
  "${blob_src_flags[@]}" ||
  fail "blob backup failed"
"$cli" blob restore \
  --input="$blob_backup" \
  --no-progress \
  --dst-app=photos \
  --dst-namespace=restored \
  --dst-blob-selfserve-payload-config-store-directory-path="$blobrestore" ||
  fail "blob restore failed"
"$cli" blob verify \
  --jobs=2 \
  --no-progress \
  --src-app=photos \
  --src-namespace=restored \
  --src-blob-selfserve-payload-config-store-directory-path="$blobrestore" ||
  fail "blob verify failed"

restored=$("$cli" blob get one \
  --output=- \
  --src-app=photos \
  --src-namespace=restored \
  --src-blob-selfserve-payload-config-store-directory-path="$blobrestore")
[ "$restored" = "first blob" ] || fail "restored blob payload differs"
