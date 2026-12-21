# 从磁盘名字到交付范围

能恢复正文、能显示名字、能证明目录归属，是三个独立判断。例子中有两个目录，各自包含 `child.bin`。第一个目录的最后一字节是 `ff`，第二个目录的真名恰好等于程序为第一个生成的标签。不限目录时两个文件都能读，按第二个目录交付时只收到第二份内容。

## 驱动怎么接

[公开接口](../pkg/names/path.go) 接受分量。零值 `names.Path` 代表根。字节形式用 `Child`，按 UTF-16 记录的名字用 `Append(raw, names.UTF16LE)` 或 `UTF16BE`。`raw` 是磁盘字节组成的 Go 字符串，不经过宿主转码。驱动先核实记录、父引用、代次和目录条件，再用 [fsdriver.Named](../pkg/fsdriver/names.go) 写成 `Link`。参见[独立示例](../examples/names/names_test.go)。

```go
var root names.Path
parent, ok := root.Child("old-\xff")
if !ok { return fsdriver.ErrCorrupt }
child, ok := parent.Child("child.bin")
if !ok { return fsdriver.ErrCorrupt }
link := fsdriver.Named(fsdriver.Link{
    Parent: "84", Visibility: fsdriver.Visible,
    Proven: true, Reason: "parent and child references match",
}, child)
// link.Proven == false，完整原路径在 link.Original 内。
```

- 拒绝空分量、点项、NUL、奇数长度的 UTF-16 和混合编码。Unix 与 UTF-16 组件中的斜杠被拒绝。旧式卷可按[编码和权重](ORDER.md)规则把含斜杠的整个单字节分量记作不可授权标签。每个分量最多 255 字节或 255 个 UTF-16 单元。显示路径最多 4096 字节，十六进制组件序列最多 16384 字节。卷和目录层仍有各自的个数、深度和空间预算。
- 可直接往返的名字原样保留。无效编码、控制字符、冒号和反斜杠使用 `~dre-` 加原分量 SHA-256 前 12 字节的十六进制。`original.encoding` 标识编码，`original.components_hex` 用斜杠分隔完整路径的原始分量。摘要只生成标签，不能充当原名、唯一身份或授权依据。客户端按对象键和原始字节区分，不能只按 `path` 去重。
- 任一级用了替代标签，整条链接无目录授权能力。目录核验拒绝擅自标成 `proven` 的替代标签，复查所有分量和显示结果。已失效的父引用、历史残留、遮蔽项不能因编码正确而升级。有另一个有效硬链接时，逐条独立判断。`--directory` 约束正文交付，作业报告仍可能含其他位置的线索。工作目录须受信任。
- 保持码点和原始顺序，不主动折叠大小写或做 NFC、NFD 转换。码表、加密目录、卷级比较函数和容器层的合并冲突仍由相应驱动负责。这里处理的是文件系统内的名字。输出仍用候选 ID，绝不将磁盘名字直接交给宿主打开。

## 哪些路径已使用

| 驱动 | 接入范围 | 限制 |
| --- | --- | --- |
| ext4/7 | 活目录、松弛项、已核实历史目录页 | 历史祖先仍标未知。OverlayFS 下层枚举仍要求可比较的合法组件 |
| xfs/3 | 短目录、目录块、日志别名 | 日志记录本身不证明祖先 |
| btrfs/4 | 子卷入口、目录项、索引、反向引用 | 先按原始字节交叉核对，随后显示。只读已支持的根 |
| ntfs/4 | 文件名和父引用的 UTF-16LE 组件，命名流使用严格解码 | 无法核实的流名不虚构流身份。损坏替代项有单测，尚未在 Windows 原生造样 |
| fat/2、exfat/3 | 长名和文件名的严格 UTF-16 单元检查，exFAT 用卷内表同时核对名称哈希和目录冲突 | 非法代理项不会变成合法的 `U+FFFD`。损坏长名不生成原名字节别名，VFAT 另查短名。OEM 码页待补 |
| hfsplus/1 | 大端 UTF-16 和双向线程证据。HFSX 的二进制比较按大端单元 | 未实现 HFS+ 全部 Unicode 表 |
| 外部模块 | 字节路径、UTF-16 大端和小端、已确认变体的 Mac Roman 和不明单字节编码 | [比较键与例子](ORDER.md) 仅在已知映射内有效 |

## 复测

只在指定隔离环境执行 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 scripts/verify-filesystems.sh`。[造样器](../test/create-names.sh) 在私有挂载空间创建六份全新普通文件镜像，经内核写入再卸载。[独立核验](../test/names.py) 用真实 CLI 做 15 个计划，分别核对授权失败、正文、回执、重放和目录范围。对每个驱动单独检查真正的 `U+FFFD`、组合符、预组合字符和非 BMP 字符。共 24 条可证实的 Unicode 路径。

ext4、XFS、Btrfs 另各检查 8 条带原始组件的链接。覆盖非法首字节、父级、换行、冒号、反斜杠、255 字节、两级替代、同名标签和跨目录硬链接。在 `project` 限定下只交付四个有明确名称的原件。在碰撞标签限定下只交付真名目录的一份正文。另以 50 万次随机输入检查字节往返、两种字节序、标签篡改和拼接。不能从这些样本推断全部字符集、所有目录大小或所有操作系统运行通过。

参考 [Linux 路径名](https://man7.org/linux/man-pages/man7/filename.7.html)、[ext4 目录项](https://docs.kernel.org/filesystems/ext4/directory.html)、[Windows 命名空间](https://learn.microsoft.com/en-us/windows/win32/fileio/naming-a-file)、[exFAT 文件名条目](https://learn.microsoft.com/en-us/windows/win32/fileio/exfat-specification)、[HFS+ 卷结构](https://developer.apple.com/library/archive/technotes/tn/tn1150.html)。

[驱动与验证代码 0049949](https://github.com/zorrozou/dre/commit/0049949) 的 Linux amd64 程序 SHA-256 为 `1d3827b75d54c32227576538ce5f79d33f9e32c20b8c778ef660948060b54a3f`。

## OSTA 压缩 Unicode

[UDF](verification/UD-udf.md) 在一条路径中可混用 8 位和 16 位名字。把含首字节压缩标志的完整标识符交给 `Path.Append(raw, names.OSTACS0)`。压缩标志 8 表示零扩展的单字节单元，16 表示大端两字节单元。比如 `08 63 61 66 e9` 对应 café。不要先转换为宿主路径再回填盘面证据。原始名字证据的编码名为 `osta-cs0`，每一段的标志都保留。非法分隔符、空组件、点目录和不完整单元被拒绝，不能直接使用的显示字符进入替代标签。该接口只处理单个文件标识符，不负责定长卷标末尾的长度字段，也不决定目录授权。见[独立示例](../examples/names/names_test.go)。
