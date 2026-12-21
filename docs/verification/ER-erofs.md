# ER01 · EROFS 目录、内联、分块和外部正文

从已授权的离线镜像查找当前目录可达的普通文件。使用 [Linux 格式说明](https://docs.kernel.org/filesystems/erofs.html)、[盘面定义](https://github.com/torvalds/linux/blob/master/fs/erofs/erofs_fs.h)、[索引与设备寻址](https://github.com/torvalds/linux/blob/master/fs/erofs/data.c)核对实现。没有挂载镜像、打开外部标签指定的路径，也没有调用系统工具来执行恢复。

## 提交一次恢复计划

单文件使用 `dre plan --source "$IMAGE" --work "$WORK" --output "$OUT" --driver erofs --include-live`。仅看清单时使用 `--list-only`，省略输出目录。按已批准的计划 ID 执行，`dre query --tree` 查看对象、名称和交付关系。硬链接共享一份内容。

多成员时把主镜像作为 `target`。附加角色 `erofs-1` 到 `erofs-32` 按盘面编号一一对应，清单顺序不决定设备编号。以下例子把角色 1 对应到名为 `aux` 的逻辑成员。

```json
{
  "members":[
    {"id":"root","path":"volume.erofs"},
    {"id":"body","path":"chunks.bin"}
  ],
  "target":"root",
  "attachments":[{"id":"aux","role":"erofs-1","view":"body"}]
}
```

```sh
dre plan --storage devices.json --driver erofs --include-live --work "$WORK" --output "$OUT" --member-sha256 "aux=$ORIGINAL_SHA256" > "$PLAN"
dre run --plan "$PLAN" --approve "$PLAN_ID"
dre query --work "$WORK" --job "$PLAN_ID" --tree
```

**设备身份。** 上面的摘要应来自采集时留存的原始记录。盘面槽位和长度只说明输入能否映射，无法确认等长文件的身份。引擎在指定摘要时逐字节核对成员，记录 `verified_members`。没有提供摘要时，文件映射将明确列出这项限制。见[成员核验](../MEMBER_CHECKS.md)。

**缺盘。** 例如已知 81920 字节的正文文件不可得，将上述 `body` 的 `path` 改为 `"missing_bytes":81920`，同时移除对缺失成员的完整摘要要求。主镜像声明的设备数量和容量仍须一致。允许分片时显式加 `--allow-partial`。没有成员记录或大小错误会判定不能装配。正文数据不可得时，只交付有证据的片段。

## 公共方法和格式职责

- [探测](../../internal/fs/erofs/disk.go)校验超级块、存在的 CRC32C、块长、元数据基址、根节点范围和外部设备表。按角色约束授权，按盘面再次核定边界。
- [目录](../../internal/fs/erofs/tree.go)逐页检查名称索引、原始字节顺序、点目录、父目录和类型。使用 [names](../NAMES.md) 保留原始名字。比较可达引用数与硬链接数，目录循环或重叠的系统区会阻止使用不可信的目录。符号链接和特殊节点不会变成主机文件。
- [文件](../../internal/fs/erofs/inode.go)分别处理紧凑和扩展 inode、平坦连续块、内联尾部、4 字节块号和 8 字节设备索引。每个设备都有独立物理地址域。使用[分配冲突检查](../CLAIMS.md)隔离与系统区或独占区重叠的对象。按格式允许完全相同的分块索引重复引用，禁止任意平坦区间重叠。
- [cluster.MapChunks](../../pkg/cluster/chunks.go) 给定成员、设备编号、卷内字节上限和完整的定长逻辑块表，返回可直接提交的文件范围。不自动把缺块当空洞。只合并相同成员中真实连续、状态与依据相同的区间。上层驱动负责解读与验证具体格式。[仓库外示例](../../examples/chunks/chunks_test.go)覆盖乱序成员、独立数据源缺失、重复引用和尾块裁切。

## 远端实测

[独立样本及原件比对](../../test/erofs.py)随 `DRE_REMOTE_LAB=1 scripts/verify-filesystems.sh` 执行。加 `DRE_FLASH=1` 后使用 erofs-utils 1.9.1 制作并抽查工具镜像。命令行、清单、重放、拒绝错误授权和工程内外的纯 Go 接口在指定远端执行。

| 样本 | 验收结果 |
| --- | --- |
| 独立构造的 3 块镜像、双盘条带 | 12 个对象、13 条路径、末尾内联、空文件、子目录、硬链接、稀疏和复用。一个物理字节丢失时保留 2 处逻辑缺口，两侧可用片段逐段一致 |
| 紧凑与扩展 inode、无内联、8 KiB 块索引、1 KiB 文件系统块配 4 KiB 分块 | 5 份镜像各 286 个对象、287 条路径、107441 字节。全部与原件逐字节一致，包含跨多个块的目录与中文名字 |
| 独立数据文件 | 4096 字节主区加 81920 字节正文，6 个对象、7 条路径。验证缺失、大小错误、拒绝错误角色、单个无效设备编号、重复来源和等长替换 |
| 损坏和边界 | 26 组卷头、目录、父链、重叠、计数及块索引故障。块表与目录各 50 万次随机测试，32 轮竞态 |
| 全空洞文件 | 此外部卷上的 16384 字节文件，`fsck.erofs --extract` 导出长度为 0。原件、`dump.erofs` 的长度、`dump.erofs --cat` 和 DRE 导出均为 16384 字节全零。样本保留这一差异 |

本轮不认定已恢复删除文件、属性、未知扩展位、压缩布局、48 位地址、元数据分区或打包碎片。只验证普通文件上的 Linux 运行。其他平台的交叉编译不代表本机运行验收。
