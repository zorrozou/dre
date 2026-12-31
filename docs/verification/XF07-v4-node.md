# XF07x　XFS V4 多叶目录

旧目录增大后，名称哈希可能分散在多张索引叶上。只读检查时可从根节点逐项核对这些索引，再查找有独立旧名依据的已释放槽位。仍使用[目录检查](XF07-v4-slots.md)的计划和确认流程。

```sh
"$DRE" plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver xfs --method v4-owners --inspect-directories > "$LAB/plan.json"
```

默认只提供有依据的旧名线索。若计划中已授权现存名称，可加 `--include-live`。工作完成后通过 `query --directory-tree` 查看。升级至 `xfs/63` 请重建旧计划和索引。名称残留无法独立确定原始路径、文件版本和字节内容。此查询没有导出文件的权限。

## 逐层核对

1. 沿用[全卷归属](IX02-v4-ownership.md)和[间接映射复读](XF07-v4-map-leaf.md)。从实际映射构造数据区、根、子索引和空闲表的地址集。根中的指针只用于选择已核对的页。任何重复、失配或缺失都不能引导读取新的盘面位置。
2. [节点解析](../../internal/fs/xfs/v4_node.go)先读一级根，检查指针与子索引集合一一对应。按哈希顺序读取叶，不按物理地址排序。核对相邻双向链接、首尾哈希与根上界、记录数和无地址记录数。跨页同一名称哈希允许存在，但不能当成独有的旧名证据。跨页重复指向同一个活动地址则拒绝该目录。
3. 将独立空闲表中的逐页最大空闲长度和每个数据页的实际解析结果核对。现存名称须能反查到索引，旧名还须满足释放区域、标签、编号、哈希和当前对象检查。目录最后一页缺失时也要撤掉此前得到的该目录线索。
4. `leaf.index` 记录根位置。首张数据页另存 `node.free` 及按路由顺序的 `node.leaves`。每张子页保留目录逻辑偏移、成员物理位置、整页 SHA-256、哈希边界和条目计数。[报告核对](../../internal/engine/directory_node_slots.go)校验范围与计数、哈希路由能否容纳可见名称及各页的互斥关系。摘要描述检查时读到的页。无元数据校验和的 V4 不能据此证明历史真实性。

格式依据为 Linux v6.12 的[目录结构](https://github.com/torvalds/linux/blob/v6.12/fs/xfs/libxfs/xfs_da_format.h)、[节点和空闲表](https://github.com/torvalds/linux/blob/v6.12/fs/xfs/libxfs/xfs_dir2_node.c)、[节点核对](https://github.com/torvalds/linux/blob/v6.12/fs/xfs/libxfs/xfs_da_btree.c)及[叶索引](https://github.com/torvalds/linux/blob/v6.12/fs/xfs/libxfs/xfs_dir2_leaf.c)。

## 何时不能使用

仅覆盖一级节点、2 至 64 张子索引、一张独立空闲表和逻辑连续的数据区。数据区最多 256 页且不超过 8 MiB，全部叶合计最多 32,768 个位置。仍受映射记录、报告体积以及计划预算约束。各数据页、额外索引叶、空闲表、间接映射页和可见名称都计入总量限制。更深层的树、多张空闲表、数据区缺页和跨映射拆开的单页在该版未覆盖。后续版本增加了[二级节点与更大的目录](XF07-v4-depth.md)。原有短目录、单块和单叶路径另行复测。

## 对照结果

[独立样本](../../test/xfs_v4_node.py)每卷创建 1,312 个不同名称并记录 inode，删除分布在 15 页上的 17 个文件。每卷有 88 张数据页，根按哈希访问 4 张逻辑顺序不同的子索引。用 `xfs_db -r` 复核 1,295 个现存名称和物理映射。再独立解码所有 BMAP 页、根、叶、空闲表、活动地址和失效哈希，与预存记录和输出逐项核对。内部日志屏蔽前后结果相同。

|块和扇区字节|前版旧名|本版旧名|旧名类型未知|默认检查读取字节|含现存名称读取字节|
|---|---:|---:|---:|---:|---:|
|4096 / 512|0|17|0|817,864|947,464|
|4096 / 4096|0|17|0|1,383,624|1,513,224|
|1024 / 512|0|17|17|786,632|916,232|

含现存名称的 1,313 项观察包括上层目录的一个名称。另测 158 处盘面变化或缺读、4 个预算边界和带 513 字节前缀的四盘条带，两处中断后各重开两次。单独改掉一个失效哈希且保持顺序时仅少这一条旧名。Go 测试覆盖五种页长的 240 个反例、取消、32 种矛盾报告、一个总量边界和 10 万次随机输入。

```sh
CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^(TestV4NodeIndex|TestDirectoryNodeSlots)$' ./internal/fs/xfs ./internal/engine
go test ./internal/fs/xfs -run '^$' -fuzz '^FuzzV4NodeRoutes$' -fuzztime=100000x -parallel 2
DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 DRE_XFS_V4=1 DRE_RESTART_TEST="$RESTART" \
  python3 test/xfs_v4_node.py "$DRE" "$XFS_62"
```

旧程序为可选的同卷对照，造样和挂载只在专用 Linux 实验环境执行。
