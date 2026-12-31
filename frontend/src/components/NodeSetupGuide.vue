<template>
  <details class="node-setup-guide">
    <summary>接入帮助</summary>
    <ol>
      <li><RouterLink to="/admin/nodes">登记服务器</RouterLink><span>建立 Zero 反向控制通道（或配置 SSH 安装内核）并确认连接正常。</span></li>
      <li><RouterLink to="/admin/protocols">创建协议服务</RouterLink><span>选择承载服务器，设置协议、监听端口与对外地址。</span></li>
      <li><RouterLink to="/admin/node-groups">配置节点组</RouterLink><span>将协议服务加入节点组，确定用户可用的节点范围。</span></li>
      <li><RouterLink to="/admin/plans">关联套餐</RouterLink><span>选择节点组并配置流量额度和销售规格。</span></li>
    </ol>
  </details>
</template>
<script setup lang="ts">
import { RouterLink } from 'vue-router'
</script>
<style scoped>
.node-setup-guide { padding: 0; font-size: 12px; }
summary { cursor: pointer; color: var(--muted-foreground); width: fit-content; }
summary:hover { color: var(--foreground); }
summary:focus-visible { outline: 2px solid var(--ring); outline-offset: 2px; }
ol { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 16px; margin: 10px 0 0; padding: 14px 18px 14px 32px; border: 1px solid var(--border); border-radius: var(--radius-card); background: var(--card); }
li { padding-left: 2px; } a { color: var(--foreground); font-weight: 600; text-decoration: none; } a:hover { color: var(--primary); text-decoration: underline; } span { display: block; color: var(--muted-foreground); margin-top: 4px; line-height: 1.5; }
@media (max-width: 800px) { ol { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
@media (max-width: 480px) { ol { grid-template-columns: 1fr; } }
</style>
