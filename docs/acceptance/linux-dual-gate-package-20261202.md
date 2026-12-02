# 双Gate验收包交付

2026-12-02，本批仅制包和离线渲染，不运行云端验收，不提交Git。

- 包：`/private/tmp/txbench-linux-dual-gate-20261202.tar.gz`
- SHA256：`ce8cf7453508ee2f51962b6e8f3b61b7f7fcab3c12a0d61136ded7451ef9bbdf`
- server：`622027b02f43faf1382b98fce5d881c67f34ea498b1c52ec7ced4c521eb0cf53`
- txbench：`dd1725844dff6795e70a29e6362b4a8b73dc8aabff4cbaeda2eb0841f949b054`
- 控制器cloud.py：`d07be97595fbe44091cb9194b1530b26d2edc3e8c7999ec0634c37a3305e98ca`

与6000会话P8基线使用的maxconn包逐文件核对，仅cloud_worker.py变化；server、txbench和所有运行资产/业务配置摘要均相同。包内所有文件摘要复核通过。真实新包离线生成6000会话、180秒双Gate配置通过：唯一Login位于gate-a，waitEndpoints包含两台Gate各自RPC端点，未执行SSH。

本批离线渲染使用192.0.2.0/24文档地址，配置位于临时目录并已回收，不可用于部署。下一步收到新Gate实例地址后，生成真实清单，完成主机身份与资源预检、上传摘要核对，再20会话联通（各Gate10），通过后6000对照（各Gate3000）。沿用两个Gate各P8、Game P6、两bot各P4与原阈值。

当前尚未上传此新归档，不将已有单Gate运行标记为双Gate验证。还需解决公网SSH未认证流量对关闭控制的影响，前轮已补齐stderr诊断，未变更云安全组。

[精简交付证据](linux-dual-gate-package-20261202.json)｜[部署指南](../cloud-deployment.md)
