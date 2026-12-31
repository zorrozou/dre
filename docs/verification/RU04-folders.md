# RU04f　按目录浏览已交付的整件

先选一组已结束的交付任务。可以从根开始逐层查看哪些目录有文件、共多少字节，然后按文件名或流查具体版本。查询只读可信工作区中的检查点，源镜像和输出盘均可离线。不会创建原名文件、链接或任何目录。

```sh
dre folders --work "$WORK" --job "$A" --job "$B" --summary
dre folders --work "$WORK" --job "$A@$SA" --job "$B@$SB" --by-size --limit 20
dre folders --work "$WORK" --job "$A@$SA" --job "$B@$SB" --by-size --limit 20 \
  --offset "$NEXT" --token "$TOKEN"
dre folders --work "$WORK" --job "$A@$SA" --job "$B@$SB" --directory '业务/北区'
dre versions --work "$WORK" --job "$A@$SA" --directory '业务/北区' --suffix .xlsx --brief
```

把摘要的两个 `sources[].snapshot` 分别填入 `SA`、`SB`。仅当上一页有 `next`，才用其偏移和当页 `token` 查询下一页。更换目录、快照、作业次序或排序时从第一页重新开始。进入下级时直接使用 `items[].directory` 返回的完整相对目录，区分大小写。避免将目录名拼接成可执行脚本。查询包含目录名，应只将结果交给获准查看的人员。

## 一份文件出现两次，究竟如何计算

一个整件回执有 `docs/report` 和 `docs2/report` 两个硬链接。在根目录的两个子目录中都能找到它。回到根统计两棵子树的并集，仍是一份整件，文件长度只加一次。若在另一个作业中又交付了相同内容，则计两份。要查相同字节的副本数和同名不同内容，使用[按内容清点](RU03-inventory.md)。

| 字段 | 统计范围 |
| --- | --- |
| `totals`、`sources[].totals` | 全批和每个作业的交付记录。进入子目录时也不缩小范围。无确认名的整件在 `without_confirmed_label`，碎片、受限截短、推断补零分别列出。 |
| `subtree` | 所选目录直接及所有下级文件，按整件回执求并集。根范围的件数等于全批整件数减无确认名的整件数。 |
| `direct` | 直接位于所选目录内的整件。 |
| `rows`、`items` | 直属子目录数量和当前页。每行是该子目录和后代的汇总。只有存在合格整件的目录才会出现。 |
| `whole`、`whole_bytes`、`jobs` | 本范围内不同整件回执数量、逻辑字节之和、有贡献的作业数。同一件可同时出现于本层和一个或多个子目录。不能直接相加。 |
| `confirmed_labels` | 每个回执内部按确认路径和流去重后再求和。流独立交付，`named_streams` 是其中带流名的整件数。 |
| `first_source`、`first_receipt` | 从零开始的作业位置和该作业中的普通回执位置，提供一个核对样本。先出现不代表更新或更可信。 |
| `original_matches`、`ntfs_shared_mapping_whole` | 分别统计交付时匹配指定原件摘要的整件、存在 NTFS 共享映射提示的整件。还需检查整批和各来源有无重叠分析未完成的提示。 |

- 只统计原作业允许范围内的已确认路径。查询返回空子树可能是没有整件、授权目录不同、只剩推断名或目录本就不存在。不能据此判断一个目录以前是空的。查看候选用 `dre query --tree`，看[诊断线索](RU03-directory-hints.md)用 `--directory-tree`，按[上级目录编号](RU04-diagnostic-subtree.md)分组加 `--hint-under`，按[目录片段](RU04-folder-find.md)查询历史版本用 `dre versions --folder-contains`。
- `checked_now` 固定为假。整件指历史回执记录了完整交付。当前导出物应另用 `dre verify` 回读，业务上的版本和归属仍须单独确认。
- [Go 接口](../../pkg/dre/folders.go)为 `dre.QueryFolders(ctx, work, dre.FolderQuery{Jobs: refs})`。一次最多 128 个不同任务，各检查点独立核对。部分完成但已结束的任务保留原状态。清单、估算、未完成、重复、快照不符和检查点损坏均不返回部分页。翻页令牌不承担权限认证。
- 每页默认 64 行，上限 256。按目录名的字节顺序排列，`--by-size` 改为先按整件字节数从大到小，同量再按名称。正偏移必须带令牌。最多 524,288 个直属子目录，保留的不同子目录名合计不超过 32 MiB。逐个复核检查点，仅保留当前层的分组。每次翻页都重新读取作业，摘要省去排序和行输出。目录数和名称字节限制同样适用于摘要。

## 验收

```sh
CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestFolderIndex' ./pkg/dre
python3 -u test/folders.py "$LAB/dre"
python3 -u test/versionmatrix.py "$LAB/dre"
CGO_ENABLED=0 go test -run '^$' -fuzz '^FuzzFolderIndex$' -fuzztime=100000x -parallel=3 ./pkg/dre
```

[专用实验室的离线对照](../../test/folders.py)混合 17 个任务、25 份普通回执，18 份整件中 10 份有确认路径，共 14 个名称。8 份整件缺少确认路径。有一份在根与子目录下同时出现，另有一份跨两个子目录。确认这两种情况均未抬高根统计。另测 28 组错误输入、最后一个任务三种重封矛盾的 6 次拒绝，以及 133 个子目录在两种排序下逐页对照。每行首个回执的摘要与制卷数据核对。

[多文件系统测试](../../test/versionmatrix.py)核对 ext4 两次交付、NTFS 三组双流与硬链接、XFS 两次各 20 个范围内的名称。范围外的其他链接未纳入。另用[单元和随机测试](../../pkg/dre/folders_test.go)检查冲突、显示替代、隐藏链接、别名、取消、字节边界与每层并集。
