# 对象号怎样落到物理块

[FS07f.1](https://github.com/zorrozou/dre/issues/31) · [公共方法](../pkg/history/objects.go) · [独立例子](../examples/objects/objects_test.go) · [造样](../test/objects.py) · [格式适配试验](../examples/objects/formatted_test.go)

一个号码在容器、卷、快照里可能指向不同位置。同一卷里，查找文件树根和查找本次检查点的缓存对象也可能需要完全不同的表。文件系统模块先验证头部和提交关系，将已知映射传给 `history.NewObjectMap`。这一步固定输入卷、逻辑块大小和已选的 [Pin](CHECKPOINTS.md)。若目标是第 4 次提交，实际能选到第 3 次，解析以第 3 次为准。

| 盘面引用 | 驱动提供 | 解析规则 |
| --- | --- | --- |
| `Physical` | 授权成员、起始块号和块数。块号可以是 0 | 直接按成员大小换算字节。拒绝混入虚拟命名空间 |
| `Virtual` | `Space`、对象号、带顺序的地址或屏障 | 选不晚于所选检查点的最后一次记录。`Until` 可给出不含终点的失效序号。过期停止，不能回查更早地址 |
| `Ephemeral` | `Space` 和当前检查点映射内的号码 | 只接受同一时点。更早检查点有同号记录也算缺项 |

## 驱动怎样用

1. 驱动定义单调、无缺口的可比窗口并通过 `history.Select` 选根。卷 UUID、树、对象号作用域由驱动组成无歧义的 `Space`，不同时间轴分别建表。先认证映射页所属根、盘面序号和键域。若只有部分范围可信，就只为可信范围建表，在中间的已知损失处插入 `Unavailable`。不能跨越未读子树猜最新记录。
2. 提供 `[]history.ObjectRecord`。到达时间相同的两条记录按冲突处理，冗余副本应先独立校验。记录最多 1048576 条。顺序采用 [Index](../pkg/history/index.go) 的规则。版本记录取代此前版本。`Until=0` 表示无额外截止，不代表磁盘上的原始零值。只有能确定有效区间的非空记录才能由驱动转换。独立且互相冲突的生命周期必须先在驱动中识别。
3. `Resolve(ctx,id)` 交付记录的 `Order`、实际检查点 `At`、成员内区间和状态。只有 `Present` 可以继续读取。地址本身不能证明物理块没有被覆盖。缺失成员的已知映射可解释，实际读取报 `ErrGap`。大范围交给正常内容映射和来源追踪。
4. `Read(ctx,id,verify)` 用于小型元数据。校验回调必传，应检查整个页的校验、身份、类型和对应版本。回调不能修改内容。无地址时返回原状态和空内容。地址存在而校验失败时保留地址、返回错误、丢弃内容。读取受 `fsdriver.Exact` 的单次上限和任务预算约束。取消后也不交付字节。
5. 映射命中后仍要验证所有权、分配变化、名称、内容和路径授权，保留卷、视图和代次。写时复制、旧地址搬移和对象重用不能靠当前块有效推定历史内容有效。

## 指定远端的结果

- 2026-12-21，Linux amd64，Go 1.26.8。32 轮竞态，每轮 32 路并发查表。50 万次随机输入逐次对照无序记录的线性查找。覆盖同号不同域、有效期、空缺、损坏、同代重复、未来记录、溢出、取消、缺成员与部分缺字节。
- [Apple File System Reference](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf) 的检查点映射、对象映射与物理对象。`mkapfs` 0.2.1 创建 128 和 256 MiB 两种空卷，后一份加 `-s`。`apfsck` 与 `fsapfsinfo` 20240429 交叉核对容器、卷 UUID、特性和零快照。每份核对 4 条临时映射、4 个物理对象映射页、容器到卷头和卷头到文件树根的 2 次虚拟地址转换。核对 Fletcher 校验、对象号、类型、事务和不同命名域。改动内存中的一个字节后失去校验。
- [NILFS2 盘面](https://docs.kernel.org/filesystems/nilfs2.html)和[内核结构](https://github.com/torvalds/linux/blob/master/include/uapi/linux/nilfs2_ondisk.h)。`mkfs.nilfs2` 与 `nilfs-tune` 2.2.11，三个 128 MiB 空卷，1、2、4 KiB 块。核对超级块、段和 super root 的 CRC，按 DAT 位图与表依次验证 7、6、6 个映射。经过检查点文件、inode 文件读到根目录的 `.` 和 `..`。三份样本第一检查点均为 1。
- 五份都只使用新建普通文件，无挂载，造样后去写权限，运行前后全盘 SHA-256 相同。这些是格式化初始布局的接口实验。只认一个确定的干净检查点、限定大小与格式的叶页或直接块。没有实现 APFS 或 NILFS2 注册驱动、历史树重放、加密、Fusion、回收迁移和删除文件恢复。

## 复测

在指定远端的独立目录准备上述工具，然后运行

```sh
export DRE_REMOTE_LAB=1 DRE_COW=1
go test -race -count=32 ./examples/objects
go test ./examples/objects -run '^$' -fuzz='^FuzzObjects$' -fuzztime=500000x -parallel=8
python3 test/objects.py
scripts/verify-driver.sh
```

整套 `scripts/verify-filesystems.sh` 仅在显式设置 `DRE_COW=1` 时造这五份镜像。日常运行和交叉编译无须上述造样工具。
