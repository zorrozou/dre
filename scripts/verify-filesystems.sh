#!/bin/sh
# Dedicated remote lab. Pass DRE_PRIVATE_MOUNT=1 to include kernel deletion
# experiments in isolated mount namespaces on brand-new, disposable images.
set -eu
if [ "${DRE_REMOTE_LAB:-}" != 1 ] || [ "$(uname -s)" != Linux ] || [ "$(id -u)" = 0 ]; then
    echo "Run as a normal user on the remote Linux lab with DRE_REMOTE_LAB=1" >&2
    exit 2
fi
umask 077
export GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-buildvcs=false PYTHONDONTWRITEBYTECODE=1
temp=$(mktemp -d)
trap 'rm -rf -- "$temp"' EXIT
trap 'exit 1' INT TERM
CGO_ENABLED=0 go build -trimpath -o "$temp/dre" ./cmd/dre
sha256sum "$temp/dre"
if [ -n "${DRE_ROLLBACK_PRIOR:-}" ]; then
    python3 -B test/offline_switch.py --help >/dev/null
fi
CGO_ENABLED=0 go build -trimpath -o "$temp/buildprobe" ./test/buildprobe
"$temp/buildprobe" "linux/$(go env GOHOSTARCH)" "$temp/dre"
python3 test/selftest.py "$temp/dre"
python3 test/workspacetest.py "$temp/dre"
python3 test/partitions.py "$temp/dre"
python3 test/memberchecks.py "$temp/dre"
CGO_ENABLED=0 go test -count=1 -run '^TestReplayWithGaps$|^Example_missing$' ./pkg/fsdriver ./examples/replay || exit 1
echo "JB02f verified replay gaps and projection"
python3 test/allocation.py "$temp/dre"
python3 test/storage.py "$temp/dre"
python3 test/qcow2.py "$temp/dre"
if [ "${DRE_HADOOP:-}" = 1 ]; then python3 test/hdfsunits.py; fi
if [ "${DRE_CLASSIC:-}" = 1 ]; then python3 test/volumeorder.py; fi
if [ "${DRE_ZPOOL:-}" = 1 ]; then
    sh test/lzjb.sh
    python3 test/pointers.py
fi
if [ "${DRE_COW:-}" = 1 ]; then python3 test/objects.py; fi
if [ "${DRE_JOURNALS:-}" = 1 ]; then
    python3 test/offlinecut.py
fi
python3 test/md.py "$temp/dre"
python3 test/member_disks.py "$temp/dre"
python3 test/compose_md.py "$temp/dre"
python3 test/mdread.py "$temp/dre"
python3 test/parity.py "$temp/dre"
python3 test/mdten.py "$temp/dre"
python3 test/mdtransition.py "$temp/dre"
python3 test/lvm.py "$temp/dre"
python3 test/pv_disks.py "$temp/dre"
python3 test/compose_lvm.py "$temp/dre"
python3 test/assembly_records.py "$temp/dre"
python3 test/storage_choices.py "$temp/dre"
python3 test/lvmread.py "$temp/dre"
python3 test/lvmsnapshot.py "$temp/dre"
python3 test/lvmthin.py "$temp/dre"
python3 test/lvmbranch.py "$temp/dre"
CGO_ENABLED=0 go test -c -o "$temp/restart" ./pkg/dre
DRE_RESTART_TEST="$temp/restart" python3 test/compose_direct.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/compose_missing.py "$temp/dre"
if [ "${DRE_PRIVATE_MOUNT:-}" = 1 ]; then
    python3 test/compose_device.py suite "$temp/dre"
fi
python3 test/dense.py "$temp/dre" "$temp/restart"
DRE_TEXT_FULL=1 DRE_RESTART_TEST="$temp/restart" python3 test/textcarves.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/translogs.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/transloghint.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/queryreports.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/receipt_lookup.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/reuse_drill.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/preview.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/customrules.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/zip_entry.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/zip_stream.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/zip_content.py "$temp/dre"
python3 test/zip_documents.py "$temp/dre"
CGO_ENABLED=0 go test -count=1 -v -run '^TestZIPDecodeExamples$' ./pkg/filecheck
DRE_RESTART_TEST="$temp/restart" python3 test/scanselect.py "$temp/dre"
python3 test/scantime.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/parallelscan.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/thresholds.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/outputprefix.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/validationwindows.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/trimcopies.py "$temp/dre"
python3 test/streams.py "$temp/dre" "$temp/restart"
python3 test/pages.py
python3 test/geometry.py
DRE_RESTART_TEST="$temp/restart" python3 test/rawtree.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/rawleaves.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/rawgaps.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/prior_gzip.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/prior_zip.py "$temp/dre"
CGO_ENABLED=0 go test -count=1 -run '^(TestDeclaredScope|TestPriorExpansionContract)$' ./pkg/dre ./internal/driver
echo "ET07g capabilities 2 14"
DRE_RESTART_TEST="$temp/restart" python3 test/blockprobe.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/probe_formats.py "$temp/dre"
python3 test/restart.py "$temp/dre" "$temp/restart"
DRE_RESTART_TEST="$temp/restart" python3 test/picture_index.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/discovery_index.py "$temp/dre"
if [ "${DRE_PRIVATE_MOUNT:-}" = 1 ]; then
    python3 test/discovery_device.py suite "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/mixed_index.py "$temp/dre"
    python3 test/discovery_device.py mixed "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/marker_selection.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/selected_page.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/source_rate.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/capture.py "$temp/dre"
    python3 test/capture_md.py "$temp/dre"
    python3 test/capture_snapshots.py "$temp/dre"
    python3 test/capture_scope.py "$temp/dre"
    python3 test/index_gaps.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/search_shards.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/batch_index.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/refresh_index.py "$temp/dre"
    python3 test/refresh_thin.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/stream_refresh.py "$temp/dre"
    python3 test/stream_profile.py "$temp/dre" --repeats 1
fi
python3 test/restore.py "$temp/dre" "$temp/restart"
python3 test/oci.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/squashfs.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/cramfs.py "$temp/dre"
python3 test/iso9660.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/romfs.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/udf.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/jffs2.py "$temp/dre"
python3 test/erofs.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/objectlist.py "$temp/dre"
if [ "${DRE_FLASH:-}" = 1 ]; then
    python3 test/erofscompressed.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/erofsconfig.py "$temp/dre"
    python3 test/lz4.py
    python3 test/lzo1x.py
    python3 test/xxh64.py
    python3 test/zstd.py
    python3 test/deflate.py
fi
python3 test/nand.py "$temp/dre"
python3 test/ubi.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/btrfs.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/btrfslzo.py "$temp/dre"
python3 test/ext4.py "$temp/dre"
python3 test/extstructure.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/extgdt.py "$temp/dre"
python3 test/ntfs.py "$temp/dre"
python3 test/ntlist.py "$temp/dre"
python3 test/ntmixed.py "$temp/dre"
python3 test/ntarray.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/nttable.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/ntexternal.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/nttable_bitmap.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/nttable_packed.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/ntvolume_bitmap.py "$temp/dre"
python3 test/ntvolume_usage.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/ntbitmap_mirror.py "$temp/dre"
python3 test/ntbitmap_array.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/nt_index.py "$temp/dre"
DRE_RESTART_TEST="$temp/restart" python3 test/nt_index_pages.py "$temp/dre"
CGO_ENABLED=0 go test -count=1 -v -run '^TestRootIndex' ./internal/fs/ntfs
DRE_RESTART_TEST="$temp/restart" python3 test/nt_root_index.py "$temp/dre"
if [ "${DRE_PRIVATE_MOUNT:-}" = 1 ]; then
    DRE_RESTART_TEST="$temp/restart" python3 test/ntboot.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/ntmixed_delete.py "$temp/dre"
    python3 test/driverfixtures.py
    python3 test/fsquality.py "$temp/dre" "$temp/restart"
    CGO_ENABLED=0 go build -trimpath -o "$temp/platformcheck" ./test/platformcheck
    python3 test/platform_roundtrip.py "$temp/dre" "$temp/platformcheck"
    python3 test/storage_roundtrip.py "$temp/dre" "$temp/platformcheck"
    python3 test/storage_lvm_roundtrip.py "$temp/dre" "$temp/platformcheck"
    python3 test/storage_stack_roundtrip.py "$temp/dre" "$temp/platformcheck"
    python3 test/blind_roundtrip.py "$temp/dre"
    python3 test/blind_dre.py "$temp/dre"
    python3 test/blind_judge.py "$temp/dre"
    python3 test/blind_pairs.py "$temp/dre"
    python3 test/indexed.py "$temp/dre"
    python3 test/selectfiles.py "$temp/dre"
    python3 test/tree.py "$temp/dre"
    python3 test/names.py "$temp/dre"
    python3 test/directory.py "$temp/dre"
    python3 test/dirinline.py "$temp/dre"
    python3 test/inlinelinks.py "$temp/dre"
    python3 test/inodes.py "$temp/dre"
    python3 test/inode_details.py "$temp/dre"
    python3 test/inode_map.py "$temp/dre"
    python3 test/inode_pointers.py "$temp/dre"
    python3 test/detached_inode.py "$temp/dre"
    python3 test/raw_inode.py "$temp/dre"
    python3 test/inode_window.py "$temp/dre"
    python3 test/directoryhistory.py "$temp/dre"
    python3 test/index_root.py "$temp/dre"
    python3 test/index_nodes.py "$temp/dre"
    python3 test/index_deep.py "$temp/dre"
    python3 test/index_history.py "$temp/dre"
    python3 test/index_empty.py "$temp/dre"
    python3 test/index_branches.py "$temp/dre"
    python3 test/index_reads.py "$temp/dre"
    python3 test/directory_hints.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestDirectoryScope' ./pkg/dre
    python3 -u test/directory_scope.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestDirectoryContains' ./pkg/dre
    python3 -u test/directory_contains.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestDirectorySnapshot' ./pkg/dre
    DRE_RESTART_TEST="$temp/restart" python3 -u test/directory_snapshot.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^(TestDirectoryEntry|FuzzDirectoryEntry)' ./pkg/dre
    python3 -u test/directory_entry.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^(TestDirectoryBatch|FuzzDirectoryBatch)' ./pkg/dre
    python3 -u test/directory_batch.py "$temp/dre"
    CGO_ENABLED=0 go test -p 2 -count=1 -v -run '^TestDirectoryParents' ./examples/directory ./internal/engine
    DRE_RESTART_TEST="$temp/restart" python3 -u test/directory_parents.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^(TestDirectoryCoverage|FuzzDirectoryCoverage)' ./pkg/dre
    python3 -u test/directory_coverage.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestDirectoryWalk' ./pkg/dre
    python3 -u test/directory_walk.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestDirectoryGap' ./pkg/dre
    python3 -u test/directory_gaps.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestCoverageGapPages' ./pkg/dre
    python3 -u test/directory_gap_pages.py "$temp/dre"
    python3 -u test/directory_gap_reference.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^(TestDirectoryFileHistory|FuzzDirectoryFileHistory)' ./internal/engine ./internal/fs/ext4
    python3 -u test/directory_file_history.py "$temp/dre"
    python3 -u test/directory_history_evidence.py "$temp/dre"
    python3 test/prior_gzip_linux.py "$temp/dre"
    python3 test/prior_zip_linux.py "$temp/dre"
    python3 test/probe_archives_linux.py "$temp/dre"
    python3 test/hint_tokens.py "$temp/dre" --bytes-only
    python3 test/dirsequence.py "$temp/dre"
    python3 test/dirintervals.py "$temp/dre"
    python3 test/fat.py "$temp/dre"
    python3 test/f2fs.py "$temp/dre"
    python3 test/hfsplus.py "$temp/dre"
    python3 test/retained.py "$temp/dre"
    python3 test/former.py "$temp/dre"
    python3 test/orphans.py "$temp/dre"
    python3 test/heldmodes.py "$temp/dre"
    python3 test/releasedmodes.py "$temp/dre"
    python3 test/closed_indirect.py "$temp/dre"
    python3 test/multilevel.py "$temp/dre"
    python3 test/opened_inline.py "$temp/dre"
    python3 test/opened_data.py "$temp/dre"
    python3 test/opened_fragments.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/opened_leaf.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/journal_gaps.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/opened_leaves.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/opened_sparse.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/opened_edges.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/opened_reservations.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/opened_filled.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/opened_slices.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/opened_staged.py "$temp/dre"
    python3 test/historical.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/extjournal.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/extbackup.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/exttables.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/backups.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/formerlog.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/extentdigest.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/initial.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/oldorphans.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/orphanlog.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/orphanhome.py "$temp/dre"
    if [ -n "${DRE_BEFORE_PREPARE:-}" ]; then
        DRE_RESTART_TEST="$temp/restart" python3 test/prepared.py "$temp/dre" "$DRE_BEFORE_PREPARE"
    fi
    python3 test/siblings.py "$temp/dre"
    python3 test/journalring.py "$temp/dre"
    python3 test/active.py "$temp/dre"
    python3 test/replay_point.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/replay_isolation.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/replay_catalog.py "$temp/dre"
    python3 test/replay_device.py "$temp/dre"
    python3 test/external_replay.py "$temp/dre"
    python3 test/replay_zero.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/replay_truncations.py "$temp/dre"
    python3 test/replay_raid.py "$temp/dre"
    python3 test/replay_stripes.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/replay_members.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/active_names.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/fastcommit.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/fastprior.py "$temp/dre"
    python3 test/digests.py "$temp/dre"
    python3 test/fragments.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/repeatedleaves.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/allocatedleaves.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/overlay.py "$temp/dre"
    python3 test/btrfsset.py "$temp/dre"
    python3 test/btrfsprofiles.py "$temp/dre"
    python3 test/reuse.py "$temp/dre"
    python3 test/allocationhistory.py "$temp/dre"
    python3 test/xfs.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsphases.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/copylimit.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/payload.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/exportworkers.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/portable.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/joined.py "$temp/dre"
    CGO_ENABLED=0 go test -c -o "$temp/observe" ./internal/source
    sh test/readonly.sh "$temp/observe" "$temp/dre" "$PWD/test/blocksource.py"
    sh test/blockcleanup.sh
    DRE_RESTART_TEST="$temp/restart" python3 test/blockindex.py suite "$temp/dre"
    python3 test/blockrestart.py suite "$temp/dre" "$temp/restart"
    DRE_RESTART_TEST="$temp/restart" python3 test/samples.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/receiptcheck.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/diagnose.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/checkpointpages.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/validationpages.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/checkpointcapacity.py "$temp/dre"
    python3 test/readprobe.py "$temp/dre"
    python3 test/trace_completeness.py
    python3 test/trace_reads.py "$temp/dre"
    python3 test/read_faults.py "$temp/dre"
    python3 test/thin_scope.py "$temp/dre"
    python3 test/classic_scope.py "$temp/dre"
    python3 test/classic_stack.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/thin_stack.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/journal_stack.py "$temp/dre"
    python3 test/index_volume.py "$temp/dre"
    python3 test/replay_scope.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/ntthin_stack.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/nttable_pairs.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsthin_stack.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfs_shared_retire.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsthin_stack.py "$temp/dre" --split-retirement
    DRE_RESTART_TEST="$temp/restart" python3 test/xfs_repeated_clear.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfs_sparse_retire.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfs_repair.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfs_parent.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfs_parent_tree.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfs_parent_streams.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsthin_stack.py "$temp/dre" --empty-checkpoints
    if [ -n "${DRE_ROLLBACK_PRIOR:-}" ]; then
        python3 test/offline_switch.py "$temp/dre" "$DRE_ROLLBACK_PRIOR" "${DRE_ROLLBACK_PIN:?}" \
            "${DRE_ROLLBACK_WORKER:?}" "${DRE_ROLLBACK_WORKER_PIN:?}"
        python3 test/offline_switch.py "$temp/dre" "$DRE_ROLLBACK_PRIOR" "${DRE_ROLLBACK_PIN:?}" \
            "${DRE_ROLLBACK_WORKER:?}" "${DRE_ROLLBACK_WORKER_PIN:?}" --empty-checkpoints
    fi
    DRE_RESTART_TEST="$temp/restart" python3 test/carve_thin.py "$temp/dre"
    nice -n 9 python3 test/large_image.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" nice -n 9 python3 test/scan_hash.py "$temp/dre"
    python3 test/storagestop.py "$temp/dre"
    if [ "${DRE_TMPFS_QUOTA:-}" = 1 ]; then
        python3 test/storagelimits.py "$temp/dre"
    else
        echo "PF01f real tmpfs limits skipped. Use DRE_TMPFS_QUOTA=1 on a capable isolated Linux host."
    fi
    python3 test/versions.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/inventory.py "$temp/dre" --images
    DRE_RESTART_TEST="$temp/restart" python3 test/delivery_catalog.py "$temp/dre" --images
    python3 test/find_cost.py "$temp/dre"
    python3 test/versionlvm.py "$temp/dre"
    python3 test/versionmatrix.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestFolderContains' ./pkg/dre
    python3 -u test/folder_find.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestFolderIndex' ./pkg/dre
    python3 -u test/folders.py "$temp/dre"
    python3 test/versionobjects.py "$temp/dre"
    python3 test/nthistory.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/ntselected.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsbackup.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsgroups.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfstruncated.py "$temp/dre"
    if [ "${DRE_XFS_V4:-}" = 1 ]; then
        DRE_RESTART_TEST="$temp/restart" python3 test/xfsv4.py "$temp/dre"
        CGO_ENABLED=0 go test -v -count=1 -run '^TestV4Primary' ./internal/fs/xfs
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_primary.py "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -v -run '^TestV4Trees' ./internal/fs/xfs
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_trees.py "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -run '^Test(V4Inspection|InspectionBinding)$' ./internal/fs/xfs ./pkg/usage
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_space.py "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -v -run '^TestV4Owner' ./internal/fs/xfs
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_owners.py "$temp/dre"
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_free.py "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -p 1 -v -run '^Test(PartitionCoverage|CarvePartitionMask|CarvePartitionScale|CarveGuardBoundaries|V4GuardScope|CarveMask)$' ./pkg/usage ./internal/engine ./internal/fs/xfs
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_ranges.py "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -v -run '^TestProfile(Limits|Scale)$' ./pkg/usage
        DRE_RESTART_TEST="$temp/restart" python3 test/allocation_profile.py "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -v -run '^TestSavedAllocation$' ./pkg/usage ./pkg/dre
        DRE_RESTART_TEST="$temp/restart" python3 test/allocation_brief.py "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -v -run '^TestV4Dir' ./internal/fs/xfs
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_directory.py "$temp/dre"
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_catalog.py "$temp/dre"
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_secondary.py "$temp/dre"
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_truncated.py "$temp/dre"
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_leaf.py "$temp/dre"
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_map_directory.py "$temp/dre"
        CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^(TestV4NodeIndex|TestDirectoryNodeSlots)$' ./internal/fs/xfs ./internal/engine
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_node.py "$temp/dre"
        CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^(TestV4DirectoryDepth|TestDirectoryNodeBranches)$' ./internal/fs/xfs ./internal/engine
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_depth.py "$temp/dre"
        CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestV4Folder' ./internal/fs/xfs
        DRE_RESTART_TEST="$temp/restart" python3 -u test/xfs_v4_folder_links.py "$temp/dre"
        CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestV4SmallMap' ./internal/fs/xfs
        DRE_RESTART_TEST="$temp/restart" python3 -u test/xfs_v4_small_maps.py "$temp/dre"
        CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^Test(V4FreeTables|DirectoryTableSlots)' ./internal/fs/xfs ./internal/engine
        DRE_RESTART_TEST="$temp/restart" python3 -u test/xfs_v4_tables.py "$temp/dre"
        CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^Test(V4Sparse|DirectorySparse)' ./internal/fs/xfs ./internal/engine
        DRE_RESTART_TEST="$temp/restart" python3 -u test/xfs_v4_sparse.py "$temp/dre"
        CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^Test(V4Untracked|DirectoryUntracked)' ./internal/fs/xfs ./internal/engine ./pkg/dre
        DRE_RESTART_TEST="$temp/restart" python3 -u test/xfs_v4_untracked.py "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -v -run '^TestFreeRanges(Scale)?$' ./pkg/usage
        CGO_ENABLED=0 go test -c -o "$temp/free-range-test" ./internal/fs/xfs
        python3 test/xfs_v4_free_ranges.py "$temp/free-range-test" "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -v -run '^TestFreeScan(Boundaries|Errors)$' ./internal/carve
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_free_scan.py "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -v -p 1 -run '^Test(FreeScanShortReads|FragmentedScratch)$' ./internal/carve ./internal/content
        python3 test/xfs_v4_free_io.py "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -p 1 -run '^TestFree(BatchEnd|BatchWide|Next)$' -v ./internal/carve ./pkg/usage
        DRE_RESTART_TEST="$temp/restart" python3 test/xfs_v4_free_batches.py "$temp/dre"
        CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestOrderedFiles' ./pkg/usage ./internal/engine ./internal/job
        CGO_ENABLED=0 go test -count=1 -p 1 -run '^Test(WorkbookSearch|WorkbookScope|SearchCells)$' -v ./internal/validate/cells ./pkg/filecheck
        CGO_ENABLED=0 go test -c -o "$temp/workbook" ./pkg/filecheck
        python3 test/workbook_xlsx.py "$temp/workbook" "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -v -run '^TestBIFFText$' ./internal/validate/biff
        python3 test/workbook_biff.py "$temp/workbook" "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -p 1 -run '^Test(WorkbookSelection|WorkbookTerm)$' -v ./internal/audit ./cmd/dre
        python3 test/workbook_receipt.py "$temp/dre"
        CGO_ENABLED=0 go test -count=1 -p 1 -run '^TestWorkbookBatch' -v ./internal/audit
        python3 test/workbook_batch.py "$temp/dre"
    else
        echo "XFS v4 checks skipped. Set DRE_XFS_V4=1 on a kernel and xfsprogs with legacy support."
    fi
    python3 test/xfsdevices.py "$temp/dre"
    python3 test/xfsresidue.py "$temp/dre"
    python3 test/xfsrealtime.py "$temp/dre"
    CGO_ENABLED=0 go test -c -o "$temp/rt-releases" ./internal/fs/xfs
    python3 test/xfsretirements.py "$temp/dre" "$temp/rt-releases"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfslogspan.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsreleased.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsdatareleased.py "$temp/dre"
    python3 test/xfsfragmented.py "$temp/dre"
    python3 test/xfsrefcount.py "$temp/dre"
    python3 test/xfsreverse.py "$temp/dre"
    python3 test/xfsowners.py "$temp/dre"
    python3 test/xfssharing.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsattrs.py "$temp/dre"
    python3 test/xfsattrleaf.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsattrtree.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsattrbmap.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsattrreads.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfslinks.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsphysical.py "$temp/dre"
    python3 test/xfsstaged.py "$temp/dre"
    python3 test/xfsreservations.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsdeferred.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfssharedfree.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfssearch.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfshistory.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsaliases.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsblockaliases.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsheldaliases.py "$temp/dre"
    CGO_ENABLED=0 go test -c -o "$temp/staged" ./internal/fs/xfs
    DRE_STAGED_TEST="$temp/staged" DRE_RESTART_TEST="$temp/restart" python3 test/xfs_staged_replacement.py "$temp/dre"
    python3 test/xfs_replacement_evidence.py "$temp/dre"
    python3 test/xfs_shared_names.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsfinalnames.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsleafnames.py "$temp/dre"
    python3 test/xfspadding.py "$temp/dre"
    CGO_ENABLED=0 go test -count=1 -v -run '^TestLogHeaderRemainder$' ./internal/fs/xfs
    DRE_RESTART_TEST="$temp/restart" python3 test/xfs_leaf_growth.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfs_exchange.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsdirnode.py "$temp/dre"
    python3 test/xfsnode_updates.py "$temp/dre"
    python3 test/xfs_unlinked_bucket.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/xfsclearhistory.py "$temp/dre"
    python3 test/join.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/freecarves.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/ext4_free_scan.py "$temp/dre"
    DRE_RESTART_TEST="$temp/restart" python3 test/ntfs_free_scan.py "$temp/dre"
    CGO_ENABLED=0 go test -count=1 -v -run '^TestBitRuns' ./pkg/cluster
    CGO_ENABLED=0 go test -count=1 -v -run '^TestBitmapWalk' ./internal/fs/ntfs
    python3 -u test/ntfs_large_allocation.py "$temp/dre"
    CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestCarveOverlay' ./pkg/usage ./internal/engine
    CGO_ENABLED=0 go test -count=1 -v -run '^TestPartitionXFS' ./internal/fs/xfs
    DRE_RESTART_TEST="$temp/restart" python3 -u test/xfs_free_scan.py "$temp/dre"
    CGO_ENABLED=0 go test -count=1 -v -run '^TestV5SpaceIndex' ./internal/fs/xfs
    python3 -u test/xfs_space_trees.py "$temp/dre"
    CGO_ENABLED=0 go test -count=1 -v -run '^TestXFSLogicalRuns' ./internal/fs/xfs
    DRE_RESTART_TEST="$temp/restart" python3 -u test/xfs_zero_ranges.py "$temp/dre"
    python3 test/stack.py "$temp/dre"
else
    echo "Kernel deletion tests skipped. Set DRE_PRIVATE_MOUNT=1 on the isolated lab."
fi
