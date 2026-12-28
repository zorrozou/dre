# FC04j　TIFF 和 BigTIFF 图像

[首版 F009、F010](../ACCEPTANCE.md) · [实现](../../internal/validate/binary/tiff.go) · [端序、上限与变异](../../internal/validate/binary/tiff_test.go) · [独立造样](../../test/tiffimages.py) · [文件内记录](../../test/streams.py)

## 使用与交付边界

扫描错位的磁盘原文时增加 `--driver tiff`。检查文件系统导出的逻辑文件时增加 `--check-stream tiff`。希望另取独立的内嵌缩略图时也选 `jpeg`。默认驱动不变。丢失原名或路径时保留未知值，不使用图像内部标签命名。

[TIFF 6.0 规格](https://www.itu.int/itudoc/itu-t/com16/tiff-fx/docs/tiff6.pdf)、[BigTIFF 定义](https://libtiff.gitlab.io/libtiff/specification/bigtiff.html)和[多页目录约定](https://libtiff.gitlab.io/libtiff/multi_page.html)允许目录位于像素之前或之后。引擎对两种字节序分别读取 32 位和 64 位指针。检查主目录、后续页、子图、EXIF、GPS 和互操作目录，以及外置字段、条带或图块的偏移和长度。未压缩的常规图像另核对行宽、分平面、末条带与边缘图块。带独立 JPEG 范围的缩略图须通过同一套 JPEG 标记检查。

1. 记录从头到最后一个被引用的字节。最后一处引用之后的空白不计入图像。内部仅接受不超过 4,095 字节的连续零填充，合计至多 1 MiB。遇到不明内容、冲突重叠或偏移循环，停止确认边界。同类完全相同的像素范围或外置字段仅占一段。
2. 最多 4,096 个目录，每个至多 4,096 项，合计不超过 65,536 项。用于遍历的单列整数上限 262,144 个，合计 1,048,576 个。另受来源授权、读取和单件上限约束。
3. 最高为 `structured`。边界可确定但不可读的像素或描述文字保留缺口，默认不交付，允许片段时逐段交付。损坏的关键表不能用于导出。无法核对整件时，给定摘要不会匹配。没有逐块解码压缩像素或证明视觉内容正确。
4. 目前不覆盖全部厂商私有指针、旧式外置 JPEG 表、无压缩的子采样 YCbCr、稀疏空图块或超限目录。不同目录指向同一子目录、存在未知空隙的原件可能被保守跳过。不会重组物理碎片或猜测未引用尾部。

## 2026-12-28 指定 Linux amd64 实验机

- 24 份独立构造的大小端、经典与 BigTIFF 布局。libtiff 4.7.0 逐页解码 36 个主页。Pillow 12.1.1 的入口未能打开本批大端 BigTIFF，保留这些样本并直接使用库核对。另由外部写入器产生并读回 12 份原件，覆盖普通存储、LZW、PackBits、Deflate、JPEG 和 Group 4。
- 36 件共 616,303 字节，按对齐、错位和紧邻三组单独评分。DRE 每组 36 件起止及摘要均相符。旧版同镜像默认与五种块大小的精确并集在对齐和错位时均为 0 件。对齐默认输出有 24 件包含全部原文但带额外尾零，计为发现。BigTIFF 是额外样本，不能据此要求旧工具覆盖。
- 36 个不支持或损坏的对象均未导出。另验 4 个关键目录或数组缺口、一个像素缺口、一个描述字段缺口、可读像素改变、截断和授权上限。缩略图既能独立选择，也可保留整张外层图片。仅保留 JPEG 头尾标记并破坏内部标记，不能交付为完整的 TIFF。
- 四来源条带包含 71 件、104,608 字节。在第 64 个候选后退出并接续，与不中断的结果逐件一致，再次接续未重复交付。10 类 164 条记录在裸盘和 SquashFS 逻辑文件中范围、等级一致，外层只交付一次。`FuzzTIFF` 完成 300,000 次变异。

## 复验

在指定机导出 `DRE_REMOTE_LAB=1` 和 `DRE_RESTART_TEST`，后者指向同一代码构建的作业测试程序。常规检查已接入 `scripts/verify.sh`。`DRE_TIFF=1` 额外启用 Pillow 与 libtiff，仅在实验机对自造样本使用，不增加 Go 引擎运行依赖。

```sh
DRE_TIFF=1 python3 test/tiffimages.py "$DRE" "$OLD"
go test ./internal/validate/binary -run='^TestTIFF' -fuzz='^FuzzTIFF$' -parallel=5 -fuzztime=300000x
python3 test/streams.py "$DRE" "$DRE_RESTART_TEST"
```
