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
- 按同一 inode 的局部版本排序，通过[公共区间方法](../RANGES.md)合并。中途截断阻断旧尾部，版本跳跃设为继承中断。只从明确的零节点生成零。原始、RTIME、zlib 三种正文分别处理。解码单元使用完整原节点边界，裁切后仍按完整输出计费。正文 CRC 失败、缺字节或未知编码会遮住这次写入的整个区间，不能退回旧内容。列清单需要扫描节点与验证存储 CRC，最终的逐文件内容复核和输出授权仍单独处理。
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
