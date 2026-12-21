# 卷内名称、编码与比较

[FS07g](https://github.com/zorrozou/dre/issues/31) · [比较键](../pkg/names/order.go) · [路径](../pkg/names/path.go) · [独立示例](../examples/order/order_test.go)

一个文件名可能有四个不同的用途。恢复证据需要原字节，显示需要字符集，查找和碰撞需要卷内比较规则，授权需要可证实的完整祖先链。它们的结论不能互相替代。

## 选择公开方法

| 输入条件 | 使用方式 | 失败处理 |
| --- | --- | --- |
| 编码是 UTF-16 或 Unix 字节序列 | 沿用 [Path.Append](NAMES.md) 和原路径证据 | 无效代理项等不能被替换成真名 |
| 有 Mac Roman 证据 | 已明确具体版本时使用 `MacRomanEuro` 或 `MacRomanCurrency`。只知道字符集用 `MacRoman` | 不明确的 `0xDB` 保留原字节。无法确认编码可用 `Opaque` |
| 卷内给出完整权重或转换表 | `names.NewOrder(enc, weights)` 复制表。每个字节或 UTF-16 单元给出 0 到 65535 的权重 | `names.Unmapped` 表示未知。只要用到它就不能判断顺序 |
| 确认二进制顺序 | `names.BinaryOrder(enc)` 按无符号字节或无符号 UTF-16 单元比较 | 比较表缺失时不要自动切换到二进制 |
| 可忽略的比较单元 | 驱动按已验证规则显式给出 `names.Ignore`。零是有效权重 | 等价名称仍然保留各自的盘面记录及身份 |

每个比较器只在同一份经确认的规则下使用。表宽是 256 或 65536。`Key(raw)` 返回只供排序和判重的字节串。`Compare(a,b)` 返回比较结果和是否可判断。两个键相同不能把原始键或父对象合并。比较器接受空目录索引键，按 255 个单元限长，UTF-16 的字节数必须为偶数。盘面字段的有效性由格式验证。多字符展开、正规化、语言相关上下文和多级排序仍需专有算法。不能把宿主 Unicode 版本用作卷上规则。

[Mac OS Roman 的映射说明](https://www.unicode.org/Public/MAPPINGS/VENDORS/APPLE/ROMAN.TXT) 记录了 Mac OS 8.5 对 `0xDB` 的调整。这里只区分这一位置，其他映射使用现代 Mac Roman，不能代表所有旧式本地编码。经典卷的原始分量可以含斜杠。`Path.Append` 将含斜杠的整个旧编码分量置换为标签，保留原始字节和编码，链接不得作为目录授权依据。NUL、点项和混用编码仍拒绝。`Opaque` 连可见 ASCII 都不声明为原名。

## 发现的回归风险与修正

[exFAT 规范 7.2.5](https://learn.microsoft.com/en-us/windows/win32/fileio/exfat-specification) 规定卷内大写表。前 128 个映射固定，更高位置不必与当前 Go 字符表一致。之前驱动使用卷内表核对哈希，但重名判断调用宿主的通用大写转换。`exfat/3` 现在对二者都使用校验过的卷内映射。损坏表和名称哈希均不提供可信路径。驱动版本变化后不能复用旧索引。

[实测脚本](../test/fat.py)在真实内核生成的临时 exFAT 镜像副本中修改两个等长目录项和一项非强制映射，重算表校验和、名称哈希、目录项组校验和。两组均在同一个原始镜像的独立副本上执行。各组均保留 30 个文件、57859 字节。只考察限定 `project` 目录的交付差异。

| 名字和盘面规则 | `7908cd6`，exfat/2 | exfat/3 | 独立预期 |
| --- | ---: | ---: | ---: |
| `é00` 与 `É00`，让 `é` 保持本身 | 24 | 26 | 26 |
| `è00` 与 `É00`，让 `è` 转换为 `É` | 26 | 24 | 24 |

第二行两个名字在该目录里有冲突。两份内容都可以随不限目录的任务恢复，都不能依赖其中一条路径证明归属。这是人为设定的两组对照，不能据此估计日常异常比例。[HFSX](verification/HF-hfsplus.md) 同步改用大端二进制比较器，原有 6 套双叉和坏卷场景复测通过。HFS+ 的完整 [FastUnicodeCompare](https://developer.apple.com/library/archive/technotes/tn/tn1150.html) 仍需另验。

## Classic HFS 试验

- 2026-12-21，指定远端 Linux amd64。只使用 hfsutils 3.2.6 新建的 16 MiB 普通文件。工具的 HOME 单独设置，`hmount` 类操作是用户态文件访问，没有内核挂载。工具会写部分保留字段。先核对原始卷，再只在新建的独立检查副本上运行 `fsck.hfs` 540.1 修正和只读复验。原始镜像摘要未变。
- [造样器](../test/volumeorder.py)用 215 个单字节探针区分 175 类等价字节。省去控制、路径分隔和工具通配字符。其余 41 个位置显式为未知。`hls` 的显示顺序和磁盘次序不同，因此只用它核对名称集合。直接从目录叶链获取探针顺序，核对反向引用和末叶。另一目录的 27 个复合名逐个读回独立正文，比较器顺序与原始叶链一致。四组大小写别名能找到正文，`StraSSe` 与 `Straße` 不合并。
- Mac Roman 的 Euro 变体逐个对照 Python 内置编码的 256 个值。最初一个符号 `0xA4` 的录入错误被对照发现，修正后全部通过。旧货币符号、未知字节、斜杠标签、混合编码、忽略权重和未知权重另有针对性用例。50 万次随机输入与整数权重序列逐项对照，32 轮竞态。
- 这是比较方法试验。探针得到的权重只用于本次样本，没有将一张不完整表当作所有 HFS 卷的默认表。未实现 Classic HFS 文件恢复驱动。

## 复测

在指定远端将 hfsutils 放入 PATH，准备 `fsck.hfs` 和相同的 FAT、exFAT、HFS+ 造样工具。`DRE_CLASSIC=1` 才启用单字节探针。

```sh
export DRE_REMOTE_LAB=1 DRE_CLASSIC=1 DRE_PRIVATE_MOUNT=1
go test -race -count=32 ./examples/order ./pkg/names
go test ./examples/order -run '^$' -fuzz='^FuzzOrder$' -fuzztime=500000x -parallel=8
python3 test/volumeorder.py
scripts/verify-driver.sh
scripts/verify-filesystems.sh
```
