---
name: aws-cli-kit
description: 将 AWS CLI 只读预检与受保护变更封装为可复用的运维能力包
---

# AWS CLI 运维能力包

本技能包是 `ops.toml` 的样例夹具。它只声明能力契约与适配器，不包含真实账号、凭证或可直接执行的运维命令。

安装时由 `silphium skill install` 识别同目录的 `ops.toml`，注册到运维能力目录；凭证由环境绑定通过 `secret_ref` 在执行时解析，不写进本文件。
