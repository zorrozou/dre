# 分层块指针与整块核验

[FS07f.2](https://github.com/zorrozou/dre/issues/31) · [公开方法](../pkg/history/pointer.go) · [独立示例](../examples/pointers/pointers_test.go) · [OpenZFS 实验](../examples/pointers/openzfs_test.go)

某逻辑页有三处副本。如果每处又落在三路镜像上，就有九次物理检查。另一种布局把一个大单元拆成多个独立段，每段还有自己的副本。公共层接收驱动验证过的地址和校验规则，保留哪一次读取被采用、哪一份失败以及哪一层发现冲突。

## 如何写一个驱动

- 只有一组等长副本时用 [Volume.ReadReplicas](REPLICAS.md)。要在读取之前核对多个副本组的成员、地址和几何时，可先用 `Volume.CheckReplicas`。
- 多层时先用 [history.Select](CHECKPOINTS.md) 固定检查点。`history.ReadPointer(ctx,volume,pin,root)` 接收已经解析好的地址树。驱动先独立核对成员与盘面身份、头部、版本、祖先引用、角色和地址下界。绝不能按照盘内路径打开外部文件。盘面专有的拆分、校验和纠删规则由驱动负责。
- 每个 `Pointer` 都给一个本次树内唯一的 `ID`、逻辑区间 `Span`、`Birth` 和检查函数 `Check`。`Birth` 是该引用首次逻辑可见的可比顺序。可以早于日志窗口的起点，须与检查点处于同一条时间轴，不能晚于父指针或根所选时点。搬移后的物理写入时间需由驱动另验。
- 叶子给 `Copies`，每个 `Run` 都覆盖整段逻辑范围。内部节点给 `Routes`，每条路径由若干有序的子节点组成，必须覆盖且仅覆盖父区间。允许各条路径有不同分段方式。两个字段只选一个。驱动要先核对拆分头再构造树，不能把头部当成正文参与父校验。相同字节在不同编码下的比较需要先统一比较域。
- 读取和校验前先复制整个有界方案。在这一次读取内，同一成员上作为独立证据的物理区间不得重复或相交。不同成员若指向同一实际来源，由驱动或存储图核对。共享一个数据块的多个文件应分别解析，不能把共享引用数当作副本数。
- 每次校验都传入完整的私有字节。返回非空原因只排除当前副本或当前路径，原因不超过 1024 字节，不能含 NUL 或无效 UTF-8。返回错误、中途取消或越界则整个读取失败。每个段核验通过后才核验完整父区间。不会拼接未各自验证的半份副本，也不认多数表决。任何层的可用内容不一致，`Conflict` 传到根。驱动无法给出独立判据时应保留这一限制，不把单份可读等同于校验通过。
- 结果 `Proof` 保留每层的 `State`、每份副本和路径的结果、按输入顺序从零编号的选择，未选中时为 -1。只有根为 `Present` 时交付 `Bytes` 和按逻辑位置排列的 `Runs`。内容交付还要走正常的归属、授权、重读和来源证明。没有候选返回 `Unavailable`，不补零。
- 单次最多 64 层、4096 个指针、65536 个末端位置、每个节点 64 条路径或副本、单元 16 MiB。逐层按区间长度乘候选数计费，总共 128 MiB，叶子另受 [ReadReplicas](REPLICAS.md) 的 64 MiB 限制。任务实际读取预算单独执行。

## 指定远端的实测

2026-12-21，Linux amd64，Go 1.26.8。分层路径 32 轮竞态、50 万次与平铺物理候选对照，另测错误时点、域、缺口、重叠、别名、整页校验、嵌套冲突、循环、取消、深度边界与回调隔离。合成多段场景要求两个子段都通过、父单元也通过。

[OpenZFS 2.4.1 的公开升级样本](https://github.com/openzfs/zfs/tree/zfs-2.4.1/tests/zfs-tests/tests/functional/cli_root/zpool_upgrade/blockfiles)来自测试工具包。用 [zdb](https://openzfs.github.io/openzfs-docs/man/master/8/zdb.8.html) 的 `-lu` 只读指定普通文件。逐项核对四份标签、池和成员标识、选中事务组、地址与根校验值。没有导入池或挂载。样本不进入本仓库。

| 核验 | 结果 |
| --- | --- |
| 样本边界 | 旧池版本 1 至 15 各一组，另有版本 1、2、3 各一组三成员镜像。18 组、24 个 64 MiB 普通文件，运行前后 SHA-256 相同 |
| 选根与地址 | 96 份所选时点的 uberblock 核对位置相关 SHA-256。18 组各从元对象集到 16 KiB 对象表，再到池目录的 `root_dataset` 条目。54 个逻辑块、184 份实际读取，逐份核对 Fletcher4。32 个压缩块再走 `PageReader` |
| 异序历史 | 第 2 和第 10 版两份样本暴露了早期测试适配器错误。不能把包含指针的页的字节序套到目标块。改用[指针声明的目标字节序](https://github.com/openzfs/zfs/blob/zfs-2.4.1/include/sys/spa.h)后，两次小端到大端转换都通过 |
| 故障 | 每个逻辑块只在内存读视图中打坏最先选中的副本一个字节。51 次从不同来源返回和完整样本相同的内容。3 次没有备用副本，均无字节。另有 54 次全部成员缺失，均未交付 |
| 压缩 | [LZJB](https://github.com/openzfs/zfs/blob/zfs-2.4.1/module/zfs/lzjb.c) 的 [纯 Go 解码](../internal/content/lzjb.go) 对照 1248 个由 2.4.1 独立生成并解码的块、36137472 字节原文，另验 100 万次随机输入。按可信逻辑长度停止，检查历史距离、有效长度和对齐余量。尾部填充必须全零且短于一个声明的对齐单位 |

这次验证到池目录为止。没有注册 OpenZFS 文件系统驱动。仍需独立验证 vdev 配置、RAID-Z、完整数据集、对象和目录、检查点选择策略、其他压缩或摘要及删除历史。真实 [gang block](https://github.com/openzfs/zfs/blob/zfs-2.4.1/module/zfs/zio.c) 的头部和嵌套链尚未造样，现有多段反例只验证公共结构。各地址层的安全性不能由一次 Fletcher 校验推断。

## 复测路径

远端准备与 OpenZFS 2.4.1 一致的 `zdb`、`zfs-test`、开发头文件、libzpool.so.7 和依赖。`DRE_ZPOOL_FIXTURES` 指向 `zpool_upgrade/blockfiles`。`DRE_ZPOOL_INCLUDE` 指向同时含 libspl、libzfs 的头文件根目录。`DRE_ZPOOL_LIB` 指向相应库目录。临时解包时按环境设置 PATH 和 LD_LIBRARY_PATH。

```sh
export DRE_REMOTE_LAB=1 DRE_ZPOOL=1
go test -race -count=32 ./examples/pointers
go test ./examples/pointers -run '^$' -fuzz='^FuzzPointer$' -fuzztime=500000x -parallel=8
go test ./internal/content -run '^$' -fuzz='^FuzzLZJB$' -fuzztime=1000000x -parallel=8
sh test/lzjb.sh
python3 test/pointers.py
```

[测试用 C 生成器](../test/ref/lzjb.c)按头文件构造 ABD 内存缓冲区，只在明确启用的独立测试中编译。最初的手工对照错误地将裸缓冲区传给库，触发了辅助进程断言，未作为任何通过依据。现在通过原生接口复核后再供 Go 对照。发行构建和常规测试不链接这个库。`scripts/verify-filesystems.sh` 只有在 `DRE_ZPOOL=1` 时运行上述两项外部对照。
