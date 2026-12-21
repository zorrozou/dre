# FC03a · 从文件内部长度确定边界

2026-12-21。纯 Go，指定远端 Linux amd64 上使用全新合成原件。本轮覆盖[登记表](../ACCEPTANCE.md)的 5 个编号，各有变体限制。其他格式、碎片重组和原工具的完整兼容性仍待验。

## 使用方法与判读

```sh
dre plan --source "$IMG" --work "$WORK" --output "$OUTPUT" \
    --driver bmp --driver webp --driver wav --driver sqlite --driver iso > plan.json
dre run --plan plan.json --approve "$PLAN_ID"
dre query --work "$WORK" --job "$PLAN_ID"
```

先检查计划、来源、输出空间和范围。`PLAN_ID` 取自已确认的计划。每种驱动可单独选择。缺省仍只开 `lucene` 与 `gzip`，新驱动及修订号进入计划。`--max-record` 默认为 256 MiB，处理更大镜像时应按实际授权调整。按目录授权时不交付匿名雕刻结果。

- `structured` 表示格式内的长度与结构约束相符，整个区间可读。没有独立正文校验，一段同长覆盖可能无法识别。`verified` 另有格式内校验依据。两类各自计入 `outer_structured_ranges`、`nested_structured_ranges` 或原有的 `outer_verified_ranges`、`nested_verified_ranges`。回执中的 `verified` 只说明导出复读一致。
- `--outer-only` 仅在完整外层也能交付时抑制内层。`--match-sha256` 只核对完整对象。有可靠边界、正文存在缺口时可显式选择 `--allow-partial`，按已知位置交付。读不全关键长度、记录越界或探测范围不够时，禁止按臆测长度交付。
- 签名字节和附加条件可以分跨读取窗口，遇不可读区间重置。批次以签名首字节为准，回推的文件起点仍受授权范围限制。探测器先确认 RIFF 类型或 BMP 的保留字段、像素位置和信息头大小，再计入标记数。文件名、原始路径和版本不会从字节边界推断。

## 规则与限制

| 编号 | 驱动 | 已验 | 仍需工作 |
| --- | --- | --- | --- |
| F007 | `bmp` | [文件头](https://learn.microsoft.com/en-us/windows/win32/api/wingdi/ns-wingdi-bitmapfileheader)与[像素行](https://learn.microsoft.com/en-us/windows/win32/api/wingdi/ns-wingdi-bitmapinfoheader)核对，带调色板、24 与 32 位、上下两种方向 | RLE、掩码、尾部配置数据、其他 DIB 变体 |
| F008 | `webp` | [WebP RIFF](https://developers.google.com/speed/webp/docs/riff_container) 的静态 VP8、VP8L、带透明层或 EXIF 的扩展头、奇数块填充及尺寸 | 动画帧、像素解码、全部辅助块的语义 |
| F019 | `sqlite` | [SQLite 主库](https://www.sqlite.org/fileformat.html) 的页号、页长、变更计数和第一页表头，包含 65536 字节页的特殊表示 | WAL、回滚日志、旧页数已过期的正文、多页完整性 |
| F020 | `wav` | [RIFF](https://learn.microsoft.com/en-us/windows/win32/xaudio2/resource-interchange-file-format--riff-) 和 [WAVEFORMATEX](https://learn.microsoft.com/en-us/windows/win32/api/mmreg/ns-mmreg-waveformatex)，8 与 24 位 PCM，奇数尾字节 | RF64、压缩音频、多个数据块、浮点及扩展格式的更多样本 |
| F048 | `iso` | [ECMA-119](https://ecma-international.org/wp-content/uploads/ECMA-119_5th_edition_december_2024.pdf) 的 32768 字节偏移主描述符、双字节序、单卷 2048 字节块、根与路径表范围、补充描述符和结束记录 | 仅交付镜像。多会话、原始光驱帧、缺少主描述符和盘外数据不由本规则推断 |

[扫描器](../../internal/carve/scan.go)和[长度检查器](../../internal/validate/binary)共享读量预算、候选预算和取消机制。RIFF 最多 8192 个块。ISO 最多检查 64 个描述符。ISO 的[卷解析](../../internal/media/iso9660/volume.go)可另用于文件系统驱动。

## 同一镜像逐字节比对

[脚本](../../test/binary.py)生成 16 份原件共 636883 字节。含 5 个 BMP、5 个 WebP、3 个 SQLite 主库、2 个 PCM 音频、1 个带两套目录的 ISO。图片用 Python 及 Pillow 12.1.1 生成，SQLite 用数据库原生库建表和完整性检查，ISO 使用 genisoimage 1.1.11、isoinfo 独立读取。测试工具仅在实验主机使用。

| 放置方式 | 原工具正确并集 | DRE 精确交付 | 差异 |
| --- | ---: | ---: | --- |
| 每份从 4096 字节整数倍开始 | 15/16 | 16/16 | DRE 另交付 65536 字节页、131072 字节的 SQLite 主库 |
| 首件在 79，逐件间隔 1 字节 | 0/16 | 16/16 | 本组原件起点错开原工具的块边界 |

原工具每个镜像分别按默认选项和 512、1024、2048、4096、65536 字节块执行。后五次采用最低筛选阈值。DRE 只选择表内五种格式。分数按正确的完整原件计，额外线索或文件数量不加分。两组均未遗漏原工具的正确交付。这个小集合无法代表其他规则、真实介质和整体误报率。

- 17、4096、1048576 字节窗口各一轮。真实输出复读并与独立原件核对，逐次核实无授权、错误授权、摘要选择、目录拒绝和续跑。
- 4 MiB 批次接缝测试含 32768 字节反推。2 万个虚假 BMP 前缀与 2 万个其他 RIFF 标记未用尽一个候选的预算。外层长度不可信时仍能交付嵌套项。
- 对每个格式引入正文缺口，严格模式不导出，显式分片模式保留精确偏移，原件摘要不能把残片升级。错误头、截短、长度限制、ISO 描述符缺字节与授权起点前移一字节均未误交付。
- 签名探测和长度检查器各通过 50 万次随机输入。四个相关包通过 16 轮竞态检查。

```sh
export DRE_REMOTE_LAB=1
scripts/verify.sh
# 指定远端具备独立造样工具时
DRE_MEDIA=1 python3 test/binary.py "$DRE"
DRE_MEDIA=1 python3 test/binary.py "$DRE" "$LEGACY_FILE_CARVER" "$NEW_PRIVATE_EVIDENCE"
go test -race -count=16 ./internal/validate/binary ./internal/carve ./internal/catalog ./internal/driver
go test ./internal/carve -run '^$' -fuzz '^FuzzProbeWindow$' -fuzztime=500000x -parallel=8
go test ./internal/validate/binary -run '^$' -fuzz '^FuzzBinaryBounds$' -fuzztime=500000x -parallel=8
```

普通验证只使用标准库与固化的两张自制小图，共 9 份。开启 `DRE_MEDIA=1` 后再做外部工具的 16 份完整复验。原工具对照使用新建私有目录，原始样本、执行记录和工具不进入公开仓库。
