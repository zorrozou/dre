# FC03b · JPEG、PNG 与 GIF 的图片边界

2026-12-21，指定远端 Linux amd64。对应[旧格式登记](../ACCEPTANCE.md)的 F001–F006。三种驱动都需显式选择。可以一次列出多项，例如 `dre plan --source "$IMG" --work "$WORK" --output "$OUT" --driver jpeg --driver png --driver gif`。审阅范围与预算后按计划执行。未指定驱动时的原有计划保持不变。

后续的 [JPEG 多图索引](FC03-multi-picture.md)支持单独保留有索引的连续多图文件和每帧。升级到 `jpeg/2` 后重新生成涉及 JPEG 的计划与索引。

## 为什么要读内部记录

一个 JPEG 中的缩略图也有结束标记。GIF 注释可以含有任意分号字节。PNG 的附加数据可恰好等于一整段结束记录。如果只搜最早的相同字节，找到的范围可能只是文件前缀。

| 对齐镜像中的原件 | 原长 | 旧工具默认输出 | DRE 逐字节匹配 |
| --- | ---: | ---: | ---: |
| 带长注释的交错 GIF | 23859 | 13974 | 23859 |
| 三帧 GIF | 59704 | 29168 | 59704 |
| 注释内含结束标记的 JPEG | 317 | 14 | 317 |
| 附加块内含结束记录的 PNG | 217 | 53 | 217 |

四个旧文件均与原件相同长度的前缀一致，合计比原件少 40888 字节。对齐镜像中，旧工具按默认及五种块大小的正确结果并集为 15/19，DRE 为 19/19。首件从偏移 79 开始、文件间隔一字节的另一组，分别为 0/19 与 19/19。两组使用相同的 19 份原件，共 237147 字节。计分包括三个格式的全部原件，每组只按完整命中计。该结果仅代表这组输入。

## 范围与分级

- [JPEG](https://www.w3.org/Graphics/JPEG/itu-t81.pdf) 检查 SOF、量化表、霍夫曼表、SOS、填充字节、重启标记与 EOI 之间的关系。普通、JFIF 与 Exif 标识分别保留。试验含多次扫描、CMYK 和重启间隔。`structured` 表示结构定界，尚未还原压缩系数或解码所有像素。不处理算术编码、无损帧、分层帧、缺外部表和未知高度。每件最多 65536 个标记、1024 次扫描。
- [PNG](https://www.w3.org/TR/png-3/) 检查 IHDR 的字段关系、调色板、连续 IDAT 和零长度 IEND，覆盖每个数据块的 CRC。包括多个数据块与空 IDAT。`verified` 只表示结构和存储校验通过。未解压图像、未核验 APNG 的帧序及所有附加语义。每件最多 65536 个数据块。
- [GIF](https://www.w3.org/Graphics/GIF/spec-gif89a.txt) 检查 87a 与 89a、画面尺寸、全局与局部色表范围、图像与扩展、子块长度和结束位置。`structured` 不代表已验证每个 LZW 码字、调色板索引和动画显示效果。控制记录与子块合计不超过 1048576 次处理。
- 显式开启 `--allow-partial` 后，长度记录仍可信的缺口可按位置导出。对 JPEG 的编码段缺字节，结束位置难以证明，保留线索。错误 PNG CRC 不交付整件，未损坏的独立内嵌件仍可交付。若已有可信原件摘要，优先使用[按 SHA-256 核对](../SELECTION.md)。

## 验收方式

[独立脚本](../../test/pictures.py)含八个小样本。远端开启 `DRE_MEDIA=1` 后用 Pillow 12.1.1 增加十一件，并对全部十九份原件逐帧解码。先在 19、4096 和 1048576 字节读取窗口中逐一核对交付位置、评级和原件摘要。再检查相邻图片、1、3、13 字节读取窗口、4 MiB 批次跨界、三组内嵌和仅交付外层、错误 CRC、超长、错误结构和缺口。额外为重复签名与重复 IHDR 设两例，前者在偏移 33 还有一件完整原件，后者没有。

[Go 测试](../../internal/validate/binary/pictures_test.go)还用标准库编码独立原件，遍历每个截断前缀、受限预算、取消和相邻成员。50 万次随机输入通过，校验及扫描包通过 32 轮竞态。旧工具参数和并集裁决与[FC03a](M3-lengths.md)一致。

```sh
export DRE_REMOTE_LAB=1
scripts/verify.sh
DRE_MEDIA=1 python3 test/pictures.py "$DRE"
DRE_MEDIA=1 python3 test/pictures.py "$DRE" "$LEGACY_FILE_CARVER" "$NEW_PRIVATE_EVIDENCE"
go test -race -count=32 ./internal/validate/binary ./internal/carve
go test ./internal/validate/binary -run '^$' -fuzz '^FuzzPicture$' -parallel=8 -fuzztime=500000x
```

原件从未交给 DRE 作长度提示。标准库与 Pillow 解码仅用于测试。没有外部解码器运行依赖。产品仍需验证更多真实变体、碎片和受损载荷的误报率。
