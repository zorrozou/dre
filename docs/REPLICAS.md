# 多份物理副本如何选择

一个逻辑页有三份副本。第一份读到了旧内容，第二份缺一字节，第三份完整。如果格式提供了独立的预期校验值，可以排除第一份，选择第三份。没有校验值或其他证据时，第一份和第三份都可读却内容不同，不能自动作决定。[仓库外示例](../examples/replicas/replicas_test.go) 用同一组输入验证了这两种结果。

## 决定使用哪种接口

| 问题 | 用法 |
| --- | --- |
| 可能是不同代的超级块、检查点或对象地址 | 根据格式验证各代次，再用 [history.Select 或 Bind](CHECKPOINTS.md) 固定目标时点 |
| 位图指定了某一版页，另一版或许已经过期 | 用 [cluster.PairTable](CLUSTER.md) 只读有效版 |
| 由条带、块组和成员映射定位一个范围 | [MapSections 与 Walk](../examples/sections/sections_test.go) 只计算地址，保留成员与已知缺段 |
| 多个位置都应存放同一代的同一段字节 | [Volume.ReadReplicas](../pkg/fsdriver/replicas.go) 对每份完整副本单独检查，再比较内容 |
| 每条路径又拆成片段或多组镜像，需要父层校验 | [history.ReadPointer](POINTERS.md) 预查完整结构、按确定顺序逐层校验，并保留失败和冲突路径 |
| 需要从其他条带及校验块重建 | 用相应存储层的重建逻辑，参见 [MD 与存储视图](STORAGE.md) |
| 同一内容有不同压缩编码或不同页头 | 先按照格式定义比较域。不能将编码不同的原始字节提交给这个逐字节比较接口后推断逻辑内容不同 |

## 驱动的调用顺序

1. 驱动核实成员身份、代次、几何和独立校验单元。确定 `logical` 的起点和长度，例如某一整页元数据或一个带校验的扇区。按确定的优先级生成 `copies []fsdriver.Run`，每个 `Span` 都应等于 `logical`。数据位置用成员 ID 和该成员范围内的物理字节偏移表示。未知和坏读可用附有原因的 `Missing` 与 `Unreadable`。不接受零填、压缩、推断或部分页作为候选。
2. 调用 `v.ReadReplicas(ctx, logical, copies, check)`。方法先校验整张地址表，任一地址无效时所有候选均不读取。同成员内重叠的物理范围拒绝。不同成员底层是否实际共用同一存储由驱动和存储图确认，证据数量不能当作独立设备数。
3. 对通过精确读取的每份内容，`check(ctx, run, raw)` 收到该份的私有字节副本。返回空字符串表示通过，非空字符串表示仅拒绝本份。原因不超过 1024 字节，必须是合法 UTF-8 且不含 NUL。不要把用户内容或凭据放到原因中。没有独立检验方法时传 `nil`。回调报错、中途取消、底层返回错误或超出预算时整次调用失败，不能沿用已读到的前一份。
4. 返回值的 `Proofs` 按输入顺序记录来源、成员版本和结论。`checked` 表示通过驱动检验，`unchecked` 表示可读但没有独立检验，`unavailable` 表示成员或字节缺失，`rejected` 表示已读内容没有通过检验。`Usable` 计数前两类，仍须先看 `Conflict`。就算后面已经有分歧，仍检查余下副本。
5. 仅当 `Conflict == false` 且 `Usable > 0` 时，`Source` 与 `Bytes` 才是第一份可用副本的来源和完整内容。所有可用副本必须逐字节相等。无校验仍需驱动判断是否足以给出映射。上层自己决定受影响的是一页、一条树分支、一个扇区还是一整个解码单元。映射与交付仍走常规验证和授权。
6. 一次最多 64 个候选，单元最多 16 MiB，候选数乘单元大小最多 64 MiB。整个任务还要遵守共用读取预算。可先逐扇区选副本，再按[压缩单元](UNITS.md)还原。独立校验的最小粒度由盘面定义，不能为了拼出结果任意缩小。

## 已验证的边界

[提交 8f567bd](https://github.com/zorrozou/dre/commit/8f567bd) 将 Btrfs 更新到 `btrfs/6`。[树页](../internal/fs/btrfs/tree.go)先核对校验、文件系统、逻辑位置、代次、层次和所属树。[数据扇区](../internal/fs/btrfs/data.go)有校验值时先验正文，明确不带校验时只比较可读副本。报告保留被拒绝的具体位置和原因。Btrfs 对单文件副本诊断最多记录前 8 项，另有计数汇总，卷级诊断最多 64 项。完整的每次比较结果由公共方法返回，不把全部成功的扇区清单写进报告。

| 在指定 Linux 测试服务器上的输入 | 逐项核验 |
| --- | --- |
| [公共层](../pkg/fsdriver/replicas_test.go) | 50 万次随机组合，每次比较正反顺序与独立参考结果。32 路并发、回调修改副本、越界和同址重复、延迟取消、异常回调、互补半页缺失、无多数裁决，竞态检测重复 10 轮 |
| [Btrfs 元数据](../internal/fs/btrfs/layout_test.go) | 系统树和根树逐份破坏校验。另在改错代次或逻辑地址后重新计算校验。仅另一份通过时选中并说明原因。两份均失败不可用，两份均通过却内容不同则记为冲突 |
| [Btrfs 内核双成员](../test/btrfsset.py) | RAID1 正常和缺一盘各 18 文件 20 路径 1527286 字节。两盘同一扇区均损坏只缺 4096 字节。无校验的 16384 字节文件发生分歧，留下两份来源依据，只交付其余 12288 字节。RAID0 分别失去一盘时保留互补的 160939 和 131072 字节 |
| 压缩与快照 | zlib 输入可在完整且独立核验的扇区间换副本。缺同一个输入扇区时，快照损失 131072 字节，当前文件损失 118784 字节。输出按各自逻辑范围核对 |

仅在隔离远端运行以下命令。内核镜像只由受限脚本在私有命名空间内新建，完整步骤见 [Btrfs 记录](verification/BT-btrfs.md)。

```sh
export DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 PYTHONDONTWRITEBYTECODE=1
go test -race -count=10 -run '^TestReplica' ./pkg/fsdriver
go test -fuzz '^FuzzReadReplicas$' -fuzztime=500000x -parallel=8 ./pkg/fsdriver
scripts/verify-driver.sh
CGO_ENABLED=0 go build -trimpath -o dre ./cmd/dre
python3 test/btrfs.py ./dre
python3 test/btrfsset.py ./dre
```

本次两轮 Linux amd64 构建 SHA-256 同为 `9902d8db853bb55f870698d6473dce10ee1ba3787677564f3e807b578cadb2d7`。结果没有覆盖 Btrfs RAID5/6，也没有验证 ZFS、ReFS 或 APFS 的专有校验规则。
