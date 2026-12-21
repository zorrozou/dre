# 叠加目录及镜像层

一个文件名可以由上层提供元数据，同时从下层读取文件内容。恢复任务要分别回答目录名是否可见、谁保存属性、哪些来源存有正文。每个回答绑定同一批已授权的独立视图。直接读取下层盘面找回某个旧对象与交付合并后的目录是两种任务。

## OV01a　公共接口

[第六个仓库外示例](../examples/overlay/overlay_test.go) 展示从 `config` 的上层元数据定位下层四个正文原字节，再通过 `fsdriver.Volume.MapObject` 读取。参阅[适配器](../pkg/namespace/adapters.go)、[目录合并](../pkg/namespace/layers.go)、[正文绑定](../pkg/namespace/bind.go)。

1. 从已授权的单层来源枚举完整目录，记录 `namespace.Node`。路径为规范相对名，使用 `.` 表示根。中间目录均需列出。名字对应层内的版本化 `fsdriver.Key`。符号链接和特种对象只能遮挡旧名，绝不打开。
2. Linux 目录使用 `namespace.Overlay(ctx, id, nodes, userXattr)`。必须根据已知配置选择 trusted 或 user 命名空间。OCI 层使用 `namespace.OCI(ctx, id, nodes)`。将层清单按最高优先级在前的顺序组织。OCI 镜像清单的常规基础层在前顺序需要先翻转。
3. 调用 `namespace.ComposeContext` 得到每个原始名字的可见性、元数据引用和正文引用。没有完整来源的层显式标记 `Missing`。不得把解析失败的上层当作空目录。
4. 准备 `map[namespace.Reference]fsdriver.Object`。键含层 ID 和原始对象键，文件区间均指向总授权内的成员。`namespace.Bind` 重建合并路径并绑定内容。不会继承底层凭自身目录记录获得的导出资格。
5. 仍由作业统一核对物理范围、目录限定、文件大小、交付和回执。只被遮蔽或来源未知的对象保留证据，不交付正文。不同层的同号 inode 不能合并，同层同对象的多个名字仍保留。

| 场景 | 处理 |
| --- | --- |
| Linux 字符设备 0:0，或零长文件带 overlay.whiteout | 标记自身及下层同名对象都不出现在合并目录 |
| 目录 overlay.opaque 为 y | 屏蔽低优先级子项，当前层新孩子保留 |
| 目录 overlay.opaque 为 x | 提示有扩展属性白化项，其余下层仍可见 |
| 仅元数据复制 | 同路径向下寻找可证明的正文来源。遇缺层、遮蔽、大小不符或硬链接别名指向不同提供者，保留未决信息 |
| OCI 的 `.wh.name` 和 `.wh..wh..opq` | 前者删除下层一项，后者遮住下层同目录内容。同一层重新创建的文件和目录不会被错误删除。两类名字在原生目录中按字面处理 |
| 路径重定向、数据专用层、带 verity 摘要的 metacopy | 暂未支持。禁止沿任意宿主路径取数或把无从核实的正文当作当前内容 |

### 证据与限制

2026-12-21 在指定 Linux amd64 远端对 `d3a9c45` 执行以下命令。两组竞态测试、六个外部示例、全包单元测试与静态检查通过。此阶段输入是已解码的目录和对象，不包含磁盘扩展属性提取和归档解析。

```sh
go test -race ./pkg/namespace ./examples/overlay
DRE_REMOTE_LAB=1 scripts/verify-driver.sh
go test ./...
go vet ./...
```

[反例](../pkg/namespace/adapters_test.go) 涵盖同一 `.wh.report` 名字两种语义、两种 xattr 前缀、同层替换前后顺序、根和子目录遮蔽、空标记、逃逸、重复名字、缺层和来源冲突。目录合并限 128 层、合计 100000 项、每路径 4096 字节、同对象最多 1024 个名字。调用方必须提供可信层顺序和完整目录。格式依据见 [Linux OverlayFS](https://docs.kernel.org/filesystems/overlayfs.html) 与 [OCI Layer](https://github.com/opencontainers/image-spec/blob/main/layer.md)。
