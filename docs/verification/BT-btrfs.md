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
