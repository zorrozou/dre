# FS07a.2 · JFFS2 主数据区

[节点与目录项的格式说明](https://sourceware.org/jffs2/jffs2-html/node3.html)、[Linux 公共盘面定义](https://raw.githubusercontent.com/torvalds/linux/master/include/uapi/linux/jffs2.h)与 [RTIME 格式说明](https://raw.githubusercontent.com/torvalds/linux/master/fs/jffs2/compr_rtime.c)用于核对字段和编码规则。实现位于[驱动](../../internal/fs/jffs2)和[解码器](../../internal/content/rtime.go)，纯 Go。CLI 只读离线主数据区镜像，无需 MTD、挂载或安装文件系统工具。

```sh
dre plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver jffs2 --include-live --allow-partial > plan.json
dre run --plan plan.json --approve "$ID"
dre query --work "$WORK" --job "$ID" --tree
```

`ID` 取自审核过的计划。若只寻找具有直接证据的删除，去掉 `--include-live`。`--allow-partial` 仅交付可读范围并记录原始偏移。缺少精确历史路径时，应在事先授权的恢复范围里按对象或候选选择。

## 判定与失败处理

- 源必须是完整且连续的 JFFS2 主数据区，或已经授权、恢复好地址关系的逻辑卷。入口在起点查找有效头与 inode 或 dirent，普通清理标记本身无法确认。支持两个字节序、4 字节对齐、清理标记、填充、已擦除区间与已标记失效的旧节点。校验公共头、目录项、名字、inode 和正文的 CRC。碰到会影响后续版本完整性的未知节点或元数据缺口，保留诊断，停止交付该视图。
- 按父目录和原始名字选当前目录项，再查 inode。父目录下同序号冲突时，不再通过它建立路径。硬链接按同一对象输出，保留多条路径。只交付普通文件。符号链接和设备文件均不跟随。文件变更和父目录变更有各自的序号，两者不能相互定时。
- 按同一 inode 的局部版本排序，通过[公共区间方法](../RANGES.md)合并。中途截断阻断旧尾部，版本跳跃设为继承中断。只从明确的零节点生成零。原始、RTIME、zlib 和 LZO 正文分别处理。解码单元使用完整原节点边界，裁切后仍按完整输出计费。正文 CRC 失败、缺字节或未知编码会遮住这次写入的整个区间，不能退回旧内容。列清单需要扫描节点与验证存储 CRC，最终的逐文件内容复核和输出授权仍单独处理。
- 删除候选需要同父、同名、紧邻的旧指向和终止零目标记录，且该对象已无当前指向。有其他硬链接时保留为存活文件。删除项使用现存祖先构建历史路径提示，`proven=false`，旧名字不授予目录交付权限。无直接删除记录的孤儿、同名覆盖和失效节点不做已删除文件交付。
- 暂限不超过 512 MiB 和 131072 个节点的离线样本，普通文件每节点展开上限 1 MiB，RTIME 上限 64 KiB。CRC 只能证明记录通过校验。块几何、异常掉电、坏块、带外区、ECC、摘要节点、扩展属性、回卷与垃圾回收后重建都尚未验收。卷标识来自输入身份和特征，不声称跨镜像唯一。

## 指定远端的验证

[独立用例](../../test/jffs2.py)从手工编码的盘面和工具造样两条路径执行。`scripts/verify-filesystems.sh` 默认运行第一类。指定远端可使用下面的扩展命令，第二类依赖临时目录中的 mtd-utils 2.3.0，只使用普通文件。外部工具只用于造样与独立检查。

```sh
DRE_REMOTE_LAB=1 DRE_FLASH=1 python3 test/jffs2.py ./dre
go test -race -count=32 -run 'TestRTIME|TestReadAndReopen' ./internal/content ./internal/fs/jffs2
go test ./internal/fs/jffs2 -run '^$' -fuzz '^FuzzImage$' -parallel=8 -fuzztime=500000x
go test ./internal/content -run '^$' -fuzz '^FuzzRTime$' -parallel=8 -fuzztime=500000x
```

| 试验 | 实际核对 | 结果与限制 |
| --- | --- | --- |
| 自建大小端，分别运行 | 17 个对象、18 条名字线索、7615 字节，含硬链接、空文件、带明确零节点的二次扩展与终止删除 | 两组均逐件比对。另查两成员 512 字节条带、清单、保存索引与按对象复用。删除为独立构造，未做真机删除 |
| 新写入 8 字节损坏 | 位翻转及缺 1 字节各一次 | 原 7000 字节里交付 6992 字节，分别位于 0、508、6987，跳过整个新写入 |
| 较大 zlib 节点损坏 | 位翻转及缺 1 字节各一次 | 只交付重写的 8 字节和明确为零的 13 字节，未扩大到其他文件 |
| 24 组元数据故障、11 组冲突或异常 | 头、名字、截断、父目录、同代、类型复用、断代、未知编码、标记失效及错误流 | 拒绝整幅视图、局部隔离或保留可读范围，逐项断言 |
| mkfs.jffs2 与 jffs2dump，大小端各 4 组 | 不压缩、限 zlib、限 RTIME、默认，含有无清理标记、硬链接、多擦除块、符号链接及中文名 | 每组 54 件、55 条存活路径、295805 字节，与造样原件逐一一致。未压缩 327680 字节，其余 196608 字节 |
| 解码与解析 | 独立重复片段模型、畸形节点、重算 CRC 后的异常字段、取消及重开 | 两组各 50 万次随机输入，32 轮专项竞态 |

## JF02 · LZO 与覆盖范围

`jffs2/2` 新增编号 7 的 [LZO 记录](https://github.com/torvalds/linux/blob/master/fs/jffs2/compr_lzo.c)。先校验记录头、节点和存储正文，再用共享 [LZO1X 解码器](../UNITS.md)核验完整输出长度。覆盖规则沿用 inode 的版本与声明范围。裁切的两个片段分别按完整压缩单元计入展开预算，原件摘要另核对。需要重建旧计划和索引。

| 指定远端的对照 | 逐字节结果 |
| --- | --- |
| [mtd-utils](https://github.com/sigma-star/mtd-utils/blob/master/jffsX-utils/compr_lzo.c) 2.3.0，显式启用 LZO 并关闭其他压缩器，大小端各含两种清理标记配置 | 四组各 54 件、55 条路径、295805 字节。相同镜像由 [b6f0b39](https://github.com/zorrozou/dre/commit/b6f0b39353870ffb056926550eae6444c8433e5c) 的版本 1 读取时完整交付 51 件、167428 字节。所有旧正确结果保留 |
| 独立编写的乱序覆盖、截断、重新扩展及末次删除 | 当前对象 7000 字节、已删除对象 1024 字节。两个字节序各 10 组异常。新节点损坏仍可取 6488 字节，旧节点损坏保留 525 字节。缺字节、错误正文 CRC、CRC 正确但流结束标志无效及解码长度不符均单独核对 |
| NAND 采集页 → UBI 静态卷 → JFFS2 → 压缩流 | 两种字节序与两种擦除块次序共 4 组。压缩输入保留标注已纠正的原始页和位置。另测两成员条带。采集器的纠正标记来自输入，未执行芯片纠错 |
| 带标记的两种字节序 | 各 5 处进程中断与原作业索引重开，按原件摘要定向取回中文路径。另有 50 万次随机盘面解析 |

一次初测把声明范围从 512 改为 511 字节并重算头校验，却仍按 512 字节计算预期。盘面声明变动后，偏移 1011 由前一条记录覆盖，因此可读 6489 字节。现在将它与另一种故障分开验证。保持声明 512 字节，只让压缩流实际输出 511 字节，即使更新了存储 CRC 也不恢复这 512 字节，仍只能交付 6488 字节。已确认的覆盖范围内不回填旧版本。

[节点对照](../../test/jffs2.py)和[采集至压缩单元](../../test/ubi.py)随 `DRE_REMOTE_LAB=1 DRE_FLASH=1 scripts/verify-filesystems.sh` 执行。设置 `DRE_BEFORE_LZO` 为上述版本 1 可执行文件路径，可复测同镜像结果。mkfs.jffs2 需提供 LZO 压缩器。引擎没有运行时外部解压依赖。
