# FC03m　核对 EMF 绘图的记录链和结束标记

## 用法

选择 `--driver emf` 雕刻增强型图元文件，或在已有文件系统映射的计划中用 `--check-stream emf` 查看逻辑流。仍只交付原始字节。默认驱动集合不变。

```sh
"$DRE" plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver emf --save-index > "$LAB/plan.json"
"$DRE" run --plan "$LAB/plan.json" --approve "$PLAN_ID"
"$DRE" query --work "$WORK" --job "$PLAN_ID" --stats
"$DRE" explain --work "$WORK" --job "$PLAN_ID" --candidate "$CANDIDATE_ID"
```

`emf/1` 的证据等级至多为 `structured`。报告在 `codec` 中单独说明结束标记的形式。兼容性变体仅用于识别有独立边界依据的原件，不改写尾部。

| 标记 | 最后一个字段 | 额外条件 |
| --- | --- | --- |
| `emf` | 符合 [EMR_EOF](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-emf/3f47fde0-0e6b-40c1-87f3-f4129af03aa1) 的记录长度 | 记录数、总长度和调色板范围相符 |
| `emf-eof-total` | 与整件长度相同 | 仅接受实测的简单图形范围，句柄数大于零 |
| `emf-eof-zero` | 为零 | 同样限制图形种类，句柄数为零 |

后两种均与标准的最后一个字段不同。必须是含有 108 字节固定部分的头，无调色板且调色板偏移为零，完整的结束记录为 20 字节。只接受点列、线、基础几何图形及其定位记录，至少两个绘图记录。不能将例外用于文字、位图或含有其他复杂对象的文件。

## 核验范围

从偏移 40 的签名开始预筛，再回到文件起点。[入口](../../internal/validate/binary/emf.go)核对[头部](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-emf/e4a35c41-e8e3-43f9-bc07-a18e99bb866d)的总长度、版本、设备尺寸、UTF-16 说明范围与终止、记录个数等。支持固定部分长 88、100、108 字节的受限形态。不接收 OpenGL 或附带像素格式描述的头部。单个头至多 64 KiB，记录至多 1,048,576 条，受用户单件和总读量限制。

[记录检查](../../internal/validate/binary/emf_records.go)逐条验算四字节对齐和剩余可用空间，根据[类型](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-emf/1eec80ba-799b-4784-a9ac-91597d590ae1)检查固定长度、点列与分组、调色板、区域、注释、[文字位置与间距数组](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-emf/dd585d0a-5d7c-4034-963a-1141af836972)或[未压缩位图范围](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-emf/89c0d808-0dea-413f-be40-2e9e51fa36ac)。缺失区不能提供元数据。预读窗口遇到缺口时，单独核对能读取的字段，内容缺口仍然按片段处理。

未覆盖任意记录种类、所有画笔与对象引用、压缩位图、图元播放语义和 EMF+ 内部命令。程序不会渲染、装载字体或执行图元。即使头尾相符，颜色或像素仍可能改变。独立摘要可以进一步确认原件。

## 远端验证

[构造和核对脚本](../../test/emf.py)使用 6 个相邻样本，从偏移 202 开始，扫描窗口 17 字节。合计 1,572 字节全部正确。两种兼容形式分别保留标记。74 个结构异常样本及 7 个截断、条件或缺口用例均未交付。正文已知缺口分别验证默认拒绝和两个授权片段。修改一个颜色值仍通过结构检查，但与原件摘要不符，指定原件时拒绝交付。四盘条带从偏移 513 恢复 716 字节，在四个位置退出再分别续跑两次。

| 独立来源 | 原件数 | 逐字节相同 | 记录数（含头尾） | 转换后的图形元素 |
| --- | ---: | ---: | ---: | ---: |
| [libUEMF 0.2.8](../../test/metafiles/chart.c) | 3 | 198,664 字节 | 7,086 | 5,664 |
| [libEMF 1.0.13](../../test/metafiles/drawing.py) | 3 | 129,736 字节 | 6,470 | 4,848 |
| [FreeHEP 2.4](../../test/metafiles/Chart.java) | 3 | 220,200 字节 | 9,097 | 7,272 |

仅对上述已经和独立原件逐字节核对的合成样本，使用 emf2svg 1.8.1 读取交付件并核对 SVG 中的矩形、椭圆、路径、文字与图像计数。未比较逐像素外观，也未将第三方渲染接入引擎。另通过[单元测试](../../internal/validate/binary/emf_test.go)、竞态检查、200,000 次变异、原有二进制格式及逻辑流回归。

```sh
export DRE_REMOTE_LAB=1
CGO_ENABLED=0 go build -trimpath -o "$LAB/dre" ./cmd/dre
CGO_ENABLED=0 go test -c -o "$LAB/restart" ./pkg/dre
python3 test/emf.py "$LAB/dre"
DRE_EMF_ROOT="$TOOLS/usr" DRE_RESTART_TEST="$LAB/restart" python3 test/emf.py "$LAB/dre"
go test -race ./internal/validate/binary
go test -run '^$' -fuzz '^FuzzEMF$' -fuzztime=200000x -parallel=2 ./internal/validate/binary
```

扩展实验使用 Linux amd64 的隔离依赖目录。需在测试进程中设置对应的命令搜索路径与动态库路径，准备 GCC、OpenJDK 21、上述两个开发库、FreeHEP 图形库及 I/O 依赖、emf2svg-conv。普通回归及 DRE 的运行均无需这些组件。
