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

[文件映射](../../internal/fs/btrfs/data.go)核对长度、实际占用和 extent。内联内容指向通过元数据校验的副本。普通正文逐扇区校验后再选副本，文件末端按实际长度截断。NODATASUM 没有独立的正文校验，明确标注，若有多个可读副本则还要求相符。已证实的空洞、未初始化的预分配区和不可确证的缺口分别记录。压缩、加密或其他未支持编码保留缺口。每个文件最多映射 1048576 个数据扇区，输出还受通用作业上限约束。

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
