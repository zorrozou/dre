# Btrfs 接入实验

[扩展清单](https://github.com/zorrozou/dre/issues/31) · [方法矩阵](../FILESYSTEMS.md) · [驱动接入](../DRIVER_GUIDE.md)

## BT01　从多个成员读取已提交的根

2026-12-21 在指定的 Linux amd64 非特权环境验证 `a4c9432`。使用 Go 1.26.8 与 btrfs-progs 6.17.1。`go test ./...`、`go vet ./...` 和带真实镜像的本包竞态测试通过。本阶段尚未注册 CLI 驱动。

1. [超级块](../../internal/fs/btrfs/super.go)只探测授权范围内的镜像位置。按文件系统 UUID、成员 UUID、成员号、事务代次、几何和树根确认身份。不会按盘上路径扫描本机或自动加入其他设备。
2. [块组映射](../../internal/fs/btrfs/chunk.go)用超级块内的系统块组读取 chunk tree。设备项和系统映射交叉验证后，为每个块组的每份副本分别构造 [MapSections](../../pkg/fsdriver/sections.go)。不同区间可以采用不同布局。同一设备上的 DUP 需使用互不重叠的位置。
3. [树读取](../../internal/fs/btrfs/tree.go)按副本验证校验和、地址、UUID、代次、属主和层级。每个父指针携带子页首键。通用 [btree](../../pkg/btree/tree.go) 校验键区间、顺序、重复页和深度。校验通过的副本仍可能彼此冲突，此时拒绝选边。
4. [根目录](../../internal/fs/btrfs/roots.go)分别保留文件树、子卷、校验树的地址与代次。子卷挂接需正反向根引用相符。只读子卷不能单凭只读位就认定为历史快照。卷根世代、树根世代和文件创建世代具有不同含义。

### 复现

在指定远端仓库根目录运行。脚本只创建本次临时普通文件，先对单盘执行独立的 `btrfs check --readonly --check-data-csum`。完整实验入口为 `scripts/verify-filesystems.sh`。

```sh
export DRE_REMOTE_LAB=1 GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-buildvcs=false
CGO_ENABLED=0 go build -trimpath -o ./dre ./cmd/dre
python3 test/btrfs.py ./dre
```

| 样本与故障 | 实际判据 |
| --- | --- |
| 192 MiB，4 KiB 扇区、16 KiB 节点，数据 SINGLE、元数据 DUP | 3 个块组，文件树 5、只读子卷 256 与校验树 7，共遍历 57 个叶条目。根引用指向 `older` |
| 两个 192 MiB 成员，数据和元数据 RAID1 | 正序、倒序、仅一盘、另一盘显式缺失都能读取根。缺盘留有记录。此组空卷只验证布局 |
| 同一盘重复、另一卷、成员代次不一致、无法读取的附盘 | 拒绝拼合 |
| 主或备超级块损坏，两份均损坏，同代根冲突 | 单份可用时选择有效副本，两份均坏不匹配，同代冲突单列 |
| root tree 和 chunk tree 各自损坏首份、两份、重算校验后篡改代次、两份均有效但内容不同 | 一份有效时记录来源，无有效副本或冲突则停止该树，不混拼 |

测试代码为 [离线造样](../../test/btrfs.py)和[只读故障注入](../../internal/fs/btrfs/layout_test.go)。BT01 这组结果只证明布局与遍历。真实 RAID0、RAID10、RAID1C3/4 的文件恢复需要独立测试，几何单测不能代替。RAID56、metadata UUID 变更、分区写入设备、未提交日志回放及旧根搜索未开放。当前只识别 CRC32C 和 SHA-256。每次打开最多访问 8192 个树块、262144 个键和 128 MiB 树页，超过预算停止。

### 格式依据

[Btrfs 磁盘结构](https://btrfs.readthedocs.io/en/latest/dev/On-disk-format.html)、[内核字段](https://codebrowser.dev/linux/linux/include/uapi/linux/btrfs_tree.h.html)、[特性位](https://codebrowser.dev/linux/linux/include/uapi/linux/btrfs.h.html)、[校验格式](https://btrfs.readthedocs.io/en/latest/Checksumming.html)及 [mkfs.btrfs](https://btrfs.readthedocs.io/en/latest/mkfs.btrfs.html)。字段解码与验收按同一批实际镜像互相核对。

## BT02　文件树、子卷与数据校验

`db34a03` 已在 [内建表](../../pkg/dre/engine.go) 注册 `btrfs`。默认不扫描现存文件。单盘读取可用下面的计划，后续按通用授权、执行、查询和恢复流程操作。若业务要找旧子卷内的文件，先核对它在顶层树中的可见路径。

```sh
dre plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver btrfs --include-live --directory older/docs
```

[文件扫描器](../../internal/fs/btrfs/driver.go)只沿已提交、可验证的根前进，树内遍历失败时隔离整棵文件树，避免把缺页当成空洞。以卷标识、树号、树代次、inode 和创建代次区分对象。将多个已证实名字保留在一个对象中。同一 inode 号在其他子卷内可以有独立的正文和名字。

[路径绑定](../../internal/fs/btrfs/directory.go)对照目录项、目录索引和 inode 反向引用。目录名的校验规则见 [内核目录项](https://codebrowser.dev/linux/linux/fs/btrfs/dir-item.h.html)和[扩展反向引用](https://codebrowser.dev/linux/linux/fs/btrfs/inode-item.h.html)。不安全或无法核对的名字不参与目录授权。根号 5 为起点，不假设默认挂载子卷就是顶层。

[文件映射](../../internal/fs/btrfs/data.go)核对长度、实际占用和 extent。内联内容指向通过元数据校验的副本。普通正文逐扇区校验后再选副本，文件末端按实际长度截断。NODATASUM 没有独立的正文校验，明确标注，若有多个可读副本则还要求相符。已证实的空洞、未初始化的预分配区和不可确证的缺口分别记录。BT02 阶段的压缩、加密或其他未支持编码保留缺口，后续 zlib 支持见 TR01b。每个文件最多映射 1048576 个数据扇区，输出还受通用作业上限约束。

### 远端判据

测试与上节共用脚本。运行 `scripts/verify.sh` 的全包检查、竞态、外部驱动、CLI 回归和五目标构建通过，实际执行平台为 Linux amd64。测试未使用实际客户数据。

| 检查项 | 结果 |
| --- | --- |
| 真实 CRC32C 镜像和 SHA-256 镜像各一份 | 每份 8 个文件、10 条路径，967616 字节逐一与制作镜像前的原件相同。每棵树包含空文件、219 字节内联、87301 字节双名字、396288 字节普通文件 |
| 顶层与只读子卷 | 两树同号文件不同正文，ID 不同。限定 `docs` 仅交付顶层 4 个。去掉 `--include-live` 交付 0 个 |
| 在源前增加 137 字节，尾部附加 333 字节 | 按范围重定位，文件身份相同，物理位置增加 137 |
| 只改顶层 87301 字节文件的第二个扇区内 1 字节 | 该文件隔离区间 `[4096,8192)`。其余 7 个文件不受影响。允许分片时精确交付 4096 和 79109 字节，均与对应原件相同 |
| 两份目录页同时更改反向索引且重算 CRC | 顶层失去相应父路径证明，不能通过目录授权。独立子卷的 4 个文件路径仍有效 |
| 中途重新打开、取消、超界游标、错卷探测、缺失 extent | 重开后结果相同。取消和错误输入未获通过。记录的分配量与推断空洞冲突时禁止交付 |

这里的 `mapped` 表示在这个提交版本中有完整可读映射。校验及回执单独列证。BT02 不承诺找回已不再被任何可见树引用的旧文件。真实多盘文件、快照共享和内核生成的预分配样本需另测。

## BT03　内核快照、共享和多成员恢复

`85d509c` 在指定远端通过了全量回归。`btrfs/2` 改变文件树发现结果，使用旧版 Btrfs 的作业须重新计划。仅使用其他驱动的计划不因此变更。

### 兼容性修正

普通只读子卷和快照的来源不同。Linux [创建快照](https://codebrowser.dev/linux/linux/fs/btrfs/transaction.c.html#1828)时可将事务号写入 ROOT_ITEM 键的偏移。[根查找](https://codebrowser.dev/linux/linux/fs/btrfs/root-tree.c.html#62)按指定键或最高偏移解析。首个真实内核样本显示，若只读偏移 0，就会漏掉键为 `(257, ROOT_ITEM, 10)` 的整棵快照。

新逻辑为同一树号保留最新项并检查非零偏移、创建事务、树代次和目录定位键。若新项不成立，不自动采用先前项冒充当前版本。父树中覆盖的范围不能代替快照中的坏区。可见快照中的文件仍记为该树的 `live` 对象，须显式指定 `--include-live`。

### 双成员使用方式

以下是 `--storage` 指定的清单示例。文件路径换成授权范围内的两个独立镜像。主目标在驱动内名为 `data`，其他视图通过角色 `btrfs` 接入。成员顺序与盘号无关。确认只剩一盘时，可直接对该盘使用 `--source`，或在清单中以 `missing_bytes` 代替缺盘的 `path`。

```json
{
  "members": [
    {"id":"east","path":"east.img"},
    {"id":"west","path":"west.img","role":"btrfs"}
  ],
  "views": [],
  "target": "east",
  "attachments": [{"id":"second","role":"btrfs","view":"west"}]
}
```

```sh
dre plan --storage "$SET" --work "$WORK" --output "$OUT" \
  --driver btrfs --include-live --directory before
```

### 造样、对照和结果

远端非特权用户设置 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1` 后运行 `scripts/verify-filesystems.sh`。单独运行可使用 `python3 test/btrfsset.py ./dre`。脚本仅允许在私有挂载命名空间内为新建的两个 192 MiB 普通文件设置临时循环设备。设备号由内核分配，每次绑定和清理均核对后端文件。没有外部路径参数。卷卸载后由普通账号执行 DRE。参见[造样脚本](../../test/create-btrfs-set.sh)和[原件比对](../../test/btrfsset.py)。

| 受控场景 | 验证结果 |
| --- | --- |
| 两盘元数据 RAID1，数据分别用 RAID1 和 RAID0 | 两种数据布局正反顺序均与原件逐字节一致。18 个对象、20 条路径、1527286 字节。子卷内有 160 个目录以触发多级树 |
| 只读快照 `before` 与当前 `home` | 同 inode 的 292011 字节文件共享头尾，仅 `[65536,77824)` 发生变化。另一个 9123 字节文件从当前树删除后仅在快照可见。目录限定只交付授权版本 |
| 空洞和预分配 | 262148 字节稀疏文件验证起始 4096 字节、中间 258048 字节零、结尾 4 字节。196608 字节预分配文件为明确定义的零 |
| 数据 RAID1 | 任意一盘缺失仍核对全部 18 个。分别损坏一份校验后只选择另一份。每个对象在统计总数之外最多列出 8 条拒绝明细 |
| 当前树一份正文损坏，另一份同扇区指定 1 字节读错 | 当前报告缺 `[65536,69632)`，快照版仍为 292011 字节。按回执逐片比对，不借旧版本填新版本 |
| 16384 字节 NODATASUM 文件两份不一致 | 不猜选受影响的扇区，剩余 12288 字节一致且可读 |
| 数据 RAID0 任一盘缺失 | 同一 292011 字节文件在两次互补试验分别读到 160939 和 131072 字节。各回执按原件位置比对，未把两次独立任务合成一份成功 |

同时运行 `scripts/verify.sh`，包括全包测试、竞态、外部驱动、雕刻回归与五目标纯 Go 构建。完整文件系统回归还覆盖分区、MD、LVM、ext4、NTFS、XFS 和跨层场景。Linux amd64 两次独立构建的 CLI SHA-256 相同，为 `c8641141c997c0812165616527e2ca03a6553ef19c11c8cea0b3f8b6a7c0531c`。

**边界**　同号异版和快照内已保留的删除前内容已验证。未回放未提交日志，未搜索已释放旧根，未验证真实设备断电和大规模卷。Btrfs 自有 RAID10、1C3、1C4 的文件样本与 Linux MD 的测试分开记账。

## TR01b · zlib 与共享压缩区间

以 [Btrfs 压缩说明](https://btrfs.readthedocs.io/en/latest/Compression.html)和[盘面格式](https://btrfs.readthedocs.io/en/latest/dev/On-disk-format.html)划定单元。`btrfs/3` 在输入成员上逐扇区校验和选择副本，将完整压缩流提交给[通用解码接口](../UNITS.md)，最后才按文件内容所需的偏移切片。压缩数据上的文件偏移不能当成物理偏移。旧版 Btrfs 作业需重新生成计划。

| 远端输入 | 结果与含义 |
| --- | --- |
| `mkfs.btrfs --compress zlib -r`，单盘，4 KiB 扇区 | 5 件 505118 字节全部匹配。另用 Python zlib 复读物理位置，逐一复算输入与输出摘要。包含原文、内联和普通压缩段 |
| 401216 字节文件的 4 个压缩单元 | 前三段各 131072 字节，最后一段声明 8192，实际解出 8000，刚好覆盖正文。预算设为 401216 时仍拒绝该文件，因为需要按 401408 计费。其他文件照常交付 |
| 第二段压缩输入改变一字节，或指定一字节缺口 | 仅损失 `[131072,262144)`。默认保留候选，开启分片后逐片按原位置核对剩余 270144 字节 |
| 双成员 RAID1，内核 `compress-force=zlib`，只读快照 | 18 件 20 名 1527286 字节全部匹配，任意缺一盘仍通过。小文件的 7 字节正文实际解出 4096 字节，额外部分需全为零，交付仅 7 字节 |
| 两份 8192 字节输入的不同扇区损坏 | 每份各取一个通过校验的扇区，拼成完整编码流后再解码。两个来源分别入账 |
| 同一输入扇区两份均坏 | 历史快照缺 131072 字节。当前版缺 `[0,65536)` 和 `[77824,131072)` 两段共 118784 字节。中间新写的 12288 字节保留。可读分片全部回到原件核对 |

单盘测试在 [btrfs.py](../../test/btrfs.py)，双盘在 [btrfsset.py](../../test/btrfsset.py)。需要支持 `mkfs.btrfs --compress` 的 btrfs-progs，本轮版本为 6.17.1。双盘使用上节的隔离命令和清理流程。`--include-live` 同样适用于可达的只读快照。此处检验的是可达树与快照文件，未搜索已释放的旧根。LZO、Zstd、加密数据及 Btrfs 原生 RAID5/6 未纳入。

在指定远端运行完整基础和文件系统回归，含静态检查、竞态、仓库外示例及五个纯 Go 构建目标。两次 Linux amd64 可执行文件 SHA-256 同为 `c2fa58dfee44f95b745e9dd7011e8b439e5470b3ed2279d61b601bc0f512f8d4`。其余系统未运行。

## FS03d · 同一代次多个物理位置

[副本选择和证据](../REPLICAS.md) 说明 `btrfs/6` 对数据扇区和元数据页的公共读法。重算校验后仍错位或代次过期的单份树块被拒绝，两份各自通过但内容不一致时不上交该页。与[超级块选代次](../CHECKPOINTS.md)分别测试。
