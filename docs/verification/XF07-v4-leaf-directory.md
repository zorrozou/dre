# XF07v　XFS V4 多页目录的名称核对

## 适用输入

在已核实卷边界和当前归属的 V4 单卷上，用 [只读目录查询](XF07-v4-slots.md)查看名称。除目录内嵌和单块外，支持一张独立叶索引引用多个分散数据页。内部日志不可读时可检查当下目录证据。没有恢复对象、交付回执或输出文件。

```sh
"$DRE" plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver xfs --method v4-owners --inspect-directories > "$PLAN"
"$DRE" run --plan "$PLAN" --approve "$PLAN_ID"
"$DRE" query --job "$PLAN_ID" --work "$WORK" --directory-tree --summary
"$DRE" query --job "$PLAN_ID" --work "$WORK" --directory-tree --hint-evidence slack --limit 30
"$DRE" query --job "$PLAN_ID" --work "$WORK"
```

默认只查已释放编号的旧名。有权限核对在用名称时，另行在计划中加 `--include-live`。建议以文件编号、原始名字节和页内位置一并查找。编号可能复用，旧名的目标代次和内容仍不确定。升级到 `xfs/59` 后重建旧计划和索引。

## 从索引到名称

[目录页定位](../../internal/fs/xfs/v4_leaf.go)沿用[全卷归属核对](IX02-v4-ownership.md)。重新读取目录记录并比对摘要。本页记录直接映射，[间接映射](XF07-v4-map-leaf.md)另行复核树页。逻辑数据区从零开始连续，每页对应一个连续物理区间，不同页可分散。最后一个映射指向逻辑偏移 32 GiB 的单张叶索引。此版本的数据区上限为 256 页且合计至多 8 MiB。`xfs/70` 的总字节上限升至 16 MiB，单叶仍限制为 256 页。

1. 索引头、条目数、排序、失效项数、末尾页数和各页最大空闲长度须吻合。非空地址按 8 字节还原并精确定位到一个目录项。不同索引项不能重复指向同一位置。索引不完整或有一页不可信时，该目录所有页一起撤回。
2. [页内核验](../../internal/fs/xfs/v4_directory.go)与单块目录共用长度、对齐、标签、名称哈希和三条最大空闲记录的检查。只允许第 0 页包含首两项自身和父目录编号。全目录主记录不得重名。
3. 仅在确知的空段内查找残留。旧名必须对应唯一的失效索引哈希。若跨页两处残留同时符合，二者均排除。编号出现在任何现存记录中也排除。合并段首编号只剩低 4 字节时，必须由卷几何保证所有可能编号均不超过 32 位。缺少类型字段时报告 `unknown`。
4. [报告](../../internal/contracts/directory.go)中的 `leaf-data` 页记录自身位置、所属 inode、代次和父编号。`leaf` 的 `ordinal` 从零开始，`pages` 为总数据页数，`index` 和 `index_sha256` 绑定共享叶的位置和读取摘要，`entries`、`stale` 记录总项数与失效项数。摘要用于复查，V4 本身仍无元数据校验和。查询树在同一个目录编号下保留各物理页的引用。
5. [引擎](../../internal/engine/directory_slots.go)拒绝缺页、重复页、序号或父编号矛盾、与索引或其他目录记录重叠、名称超过索引项数、旧名哈希冲突等报告。普通目录检查和历史目录不得携带该证据。页面和名称合计仍受计划和 32,768 项上限控制。另有报告大小与读取预算。多层索引、间接映射、缺页拼接和根据诊断推导原路径授权均不在本项范围。

格式依据见 Linux v6.12 [目录布局](https://github.com/torvalds/linux/blob/v6.12/fs/xfs/libxfs/xfs_da_format.h)、[目录叶](https://github.com/torvalds/linux/blob/v6.12/fs/xfs/libxfs/xfs_dir2_leaf.c)和[数据页](https://github.com/torvalds/linux/blob/v6.12/fs/xfs/libxfs/xfs_dir2_data.c)。

## 隔离验证

[实验脚本](../../test/xfs_v4_leaf.py)先建立 204 个空文件，完整记录文件名与编号，再删除分布于三页的 8 个。使用独立工具 `xfs_db -r` 查看物理映射及仍存在的 196 行。在这些数据页内按原名字节独立查找和复核位置。每卷都屏蔽整个日志后重跑两种查询，并与日志可读时逐项比较。

| 块与扇区大小 | 分散数据页 | 旧版旧名线索 | 新版旧名线索 | 含在用项的名称记录 | 默认读取字节 | 含在用项读取字节 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 4096 / 512 | 4 | 0 | 8 | 205 | 166,600 | 186,300 |
| 4096 / 4096 | 4 | 0 | 8 | 205 | 453,832 | 473,532 |
| 1024 / 512 | 3 | 0 | 8 | 205 | 135,368 | 155,068 |

205 条包含 1 个现存目录名、196 个现存文件名和 8 个残留名。缺少类型字段的布局中，8 个旧名均作为类型未知列出。结果只验证名称线索。文件为空，不能用本表估计内容恢复率。

另核对 59 个断读和变动、3 项预算、按旧名分三页查询、前置 513 字节的四盘条带及两次中断后分别重入两次。独立模型核对 5 种页大小和 70 处异常、35 处报告矛盾和 100,000 次随机输入。复跑原有单块目录、ext4 目录历史、竞态检查和仓库外使用示例。

```sh
go test -count=1 -run '^(TestV4LeafIndex|TestLeafSlotEvidence)$' ./internal/fs/xfs ./internal/engine
go test ./internal/fs/xfs -run '^$' -fuzz '^FuzzV4LeafIndex$' -fuzztime=100000x -parallel 2
DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 DRE_XFS_V4=1 DRE_RESTART_TEST="$RESTART" \
  python3 test/xfs_v4_leaf.py "$DRE" "$XFS_58"
```

最后的旧 CLI 参数只用于前后对照，可省略。造样仅使用独立的 Linux 测试机。
