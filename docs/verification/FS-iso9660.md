# FS06b / FS06c · ISO 9660 的三种目录

2026-12-21。指定远端，Linux amd64、Go 1.26.8。`iso9660/1` 支持单会话、单卷、2048 字节逻辑块、首个主卷描述符位于第 16 扇区的普通镜像。只读现存文件，不挂载镜像。底层也可先[组合多块盘](../STORAGE.md)。[镜像雕刻](M3-lengths.md)的 `iso` 与此驱动共用[卷描述符解析](../../internal/media/iso9660/volume.go)。

## 选取目标

| 目的 | 传给 `dre plan` 的参数 |
| --- | --- |
| 查看一个无分区表镜像可能藏在哪 | `--find-volumes --driver iso9660` |
| 交付完整镜像字节 | `--driver iso`，按授权设置 `--max-record` |
| 查看主目录中的文件清单 | `--driver iso9660 --include-live --list-only` |
| 按一个目录来源执行 | `--driver iso9660 --include-live --method joliet --directory Doc` |
| 对照三套文件名 | `--driver iso9660 --include-live --method primary --method joliet --method rock-ridge --list-only` |

每次先审阅并确认[计划](../../README.md)。不指定方法默认只读 `primary`。不同方法在 `key.tree` 和 `links[].layer` 分开，按原目录记录的字节位置建立对象号。主目录保留版本后缀。Joliet 使用大端双字节标识，Rock Ridge 从 SUSP 记录取 POSIX 名称。三个来源可引用同一段正文。即使记录地址相同，也不能据此把一种目录的授权赋予另一种目录。同号选择有歧义时按[候选 ID](../SELECTION.md)区分。指定的目录树缺失时报告原因，不切换到其他树。

## 实现边界

- [ECMA-119](https://ecma-international.org/wp-content/uploads/ECMA-119_5th_edition_december_2024.pdf) 规定的双字节序字段、卷序号、块大小、根目录和描述符结束记录共同确定范围。两份必需路径表逐项一致后，还检查实际目录、父目录和层级。文件占用、目录、路径表、卷头及已识别的扩展块经[区间冲突检查](../CLAIMS.md)。每套目录单独判断。
- [Joliet](https://nick-black.com/dankwiki/images/7/73/Microsoft_Joliet_Spec.pdf) 使用对应补充描述符的根。观察到造样程序把一个 184 字节的 ASCII 名截取到 64 个字符，按该树实存值报告，完整长名在 Rock Ridge 中可见。
- [Rock Ridge](https://bitsavers.org/projects/cdrom/Rock_Ridge_Interchange_Protocol.pdf) 需有 `SP` 与 `RRIP_1991A` 扩展声明，校验 `PX` 文件类型，拼接 `NM`，限制 `CE` 的范围、次数和循环。损坏的子目录不交付，独立同级目录继续处理。没有实现目录搬迁、跨扇区扩展区域、压缩属性和任意扩展。链接和设备节点不跟随、不创建。
- 对一个非空对象，按连续目录记录组确定逻辑长度，[JoinParts](../PARTS.md)按文件顺序拼接，不能把物理块号排序后再写出。未结束的记录组、续段标识变更或同目录重名使该目录失去依据。每个文件最多 4096 段。未实现交错数据、扩展属性块、多会话拼接、跨卷、任意共享文件和删除历史。
- 每个主路径表最多 8 MiB，单目录最多 16 MiB，每套目录的累计目录正文最多 64 MiB，记录总量不超过 131072 条。目录不可用时只能排除已知的元数据范围，不能宣称已核对整卷所有权。无独立正文校验和，交付按映射评级。
- `primary` 与 `joliet` 只读本视图的普通记录。链接在这两套视图中可能只有一个零长度记录，报告附上跨视图类型未知的提示。需要区分 POSIX 文件类型时用 `rock-ridge`。

## 独立造样与反例

[脚本](../../test/iso9660.py)中的 98304 字节小镜像含 13 份文件、4923 字节。首次扫描与索引选择均正确。三段文件依次位于第 38、25、45 块，长度分别为 2048、2048、101 字节。`isoinfo` 独立提取 4197 字节并与原文一致。另用 bsdtar 3.8.5 直读这个刻意倒序的布局时，工具报告物理位置回退，只读出第一段。判分始终以生成镜像前的原件为准。

- 第二段从偏移 47 起丢失 73 字节。保留四片共 4124 字节，文件内起点为 0、2048、2168、4096。使用三个独立切片做 512 字节条带，13 份文件仍逐件相同。
- 镜像前填 99 字节，找卷命中起点与精确长度。跨范围恢复、签名缺字节、14 个元数据错误、5 个关键字节缺失、9 个空间冲突分别复核。单个文件与系统区冲突时保留其余 12 件。
- genisoimage 1.1.11 制作的第二种盘面有 86 件 77888 字节。三种方法分别精确交付全部正文，包含大小写不同、中文、长名、多页目录和空文件。交叉核对 `isoinfo`、`bsdtar` 和独立原件。三种目录都按精确候选、目录授权和重开复测。
- 破坏 Joliet 路径表后主目录与 Rock Ridge 仍各有 86 件。在 Rock Ridge 的多页目录中只丢一个字节，保留其他 8 件，Joliet 仍有全部 86 件。名称分隔符、同名、扩展区间缺口、循环、错扩展声明、四处元数据误指和两条符号链接分别有反例。
- [公共验收器](../DRIVER_CHECKS.md)用 8 件与 1 件的批次核对 13 件和两次重开。目录页、路径表和扩展字段分两组各 50 万次随机输入。32 轮竞态检查。

```sh
export DRE_REMOTE_LAB=1
CGO_ENABLED=0 go build -trimpath -o dre ./cmd/dre
python3 test/iso9660.py ./dre
# 测试机可使用 genisoimage、isoinfo 与 bsdtar 时，再核实独立工具与三种目录
DRE_MEDIA=1 python3 test/iso9660.py ./dre
go test -race -count=32 ./internal/fs/iso9660 ./pkg/namespace
for f in FuzzDirectory FuzzNamespaces
do
    go test ./internal/fs/iso9660 -run '^$' -fuzz "^$f$" -fuzztime=500000x -parallel=8
done
```

普通回归的 `scripts/verify-filesystems.sh` 包含小镜像、跨盘条带与反例。`DRE_PRIVATE_MOUNT=1` 另调度全部内置驱动的公共验收。造样和判分程序不属于发行程序依赖。
