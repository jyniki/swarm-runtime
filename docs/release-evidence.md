# Runtime native 验收证据摘要

本页只记录当前 native Runtime 的可复核验收范围。历史网关、旧 Provider 和旧配置实验已移入 `docs/archive`，不属于当前发布门槛。

## 当前已验证

| 范围 | 证据 |
| --- | --- |
| Go Runtime | `make verify`：race、边界检查、`go vet`、模块校验通过 |
| Native route | `integrations/test_native_routes.py`：端点配置、密钥隔离和 fail-closed 路由通过 |
| Model chain | 合成服务覆盖正常链、自动返工、分类失败、Controller/Worker 中断、额度耗尽和限流停止 |
| Public contract | `integrations/test_public_schema.py`：`swarm/4` 六类公开 envelope、诊断顺序和脱敏字段通过 |
| Studio provider setup | 本机 Codex、Pi、DSH、Jcode 配置发现、三端点手动输入和项目外六字段 JSON 导入通过 |
| Model catalog | 当前配对 Runtime 经授权查询回环服务；旧启动标识、只读和 Git 基线漂移拒绝；不发起任务 |

以上结果使用自建 Demo、回环服务或离线夹具，不代表真实模型账号、真实额度、远端节点或正式签名已经放行。

## 当前路由职责

- Codex → `group/swarm-controller` → 每实例显式选择的总控模型
- Jcode → `group/swarm-worker` → 每实例显式选择的 Worker 模型
- Classifier → 每实例显式选择的分类模型
- 两个生成组使用 `effort=auto`、`stays=turn`

请求档位、分类建议、实际发送档位、服务模型和供应商生效档位分别记录；缺失证据保持 `unknown`，不从配置推断。

## 尚未放行

真实模型服务、`rt_dev` 同版恢复、正式 Developer ID 签名与公证、Orca 正式 Bot、T3/Multica 真实宿主和开源首个 tag 仍需各自的独立验收记录。未完成项不能由本页的模拟结果替代。
