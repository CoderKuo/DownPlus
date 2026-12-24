import { CircleAlert } from 'lucide-react'

function Message({ code }: { code: string }) {
  switch (code) {
    case 'fleet.config': return <>无法读写节点配置。请检查配置文件和目录权限。</>
    case 'fleet.node': return <>请填写不超过 48 个字符的节点名称。</>
    case 'fleet.origin': return <>地址只能包含协议、主机和端口。远程须用 HTTPS，仅数字回环 IP 可用 HTTP。</>
    case 'fleet.token': return <>请输入 Daemon 生成的 64 位十六进制管理令牌。</>
    case 'fleet.duplicate': return <>节点名称或地址已存在。</>
    case 'fleet.limit': return <>最多可保存 64 个节点。</>
    case 'fleet.missing': return <>该节点已移除，请重新打开多设备任务。</>
    case 'fleet.locked': return <>本次会话已断开，请重新输入管理令牌。</>
    case 'fleet.link': return <>请使用公开的 HTTP(S) 文件直链，不含登录信息、授权、参数或片段。</>
    case 'fleet.search': return <>请选择已授权节点，输入不超过 256 个字符的名称。</>
    case 'fleet.source': return <>本机任务已变化或不适合接力，请刷新并重新选择。</>
    case 'fleet.review': return <>确认已失效，请重新检查接力信息。</>
    case 'fleet.closed': return <>多设备服务已关闭，请重新打开应用。</>
    case 'fleet.network': return <>无法连接节点。请检查地址、网络和 Daemon 运行状态。</>
    case 'fleet.timeout': return <>连接超时。请检查网络后刷新节点。</>
    case 'fleet.certificate': return <>无法验证节点证书。请检查主机名和证书有效期。</>
    case 'fleet.redirect': return <>节点返回了重定向，已停止连接。请直接添加最终服务地址。</>
    case 'fleet.auth': return <>管理令牌无效。请断开连接，重新输入该节点的令牌。</>
    case 'fleet.forbidden': return <>节点拒绝访问。请确认地址与 Daemon 配置一致，并检查任务权限。</>
    case 'fleet.notFound': return <>节点没有此接口或任务，请检查服务地址并刷新。</>
    case 'fleet.conflict': return <>任务已存在、状态有变化或节点已满，请刷新后确认。</>
    case 'fleet.rejected': return <>节点拒绝了请求。请检查任务和公网下载链接。</>
    case 'fleet.busy': return <>节点请求过于频繁，请稍后刷新。</>
    case 'fleet.server': return <>节点服务异常。请检查 Daemon 后重试。</>
    case 'fleet.response': return <>未收到有效的 Daemon 响应，请核对节点地址和服务版本。</>
    default: return <>操作失败，请稍后重试。</>
  }
}

export function Problem({ code }: { code: string }) {
  if (!code) return null
  return <div className="fleet-problem" role="alert"><CircleAlert size={15} /><span><Message code={code} /></span></div>
}
