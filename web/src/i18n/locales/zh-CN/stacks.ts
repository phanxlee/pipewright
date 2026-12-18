export default {
  title: 'Stack',
  subtitle: '跨所有「Docker Stack部署节点」服务器，在页面加载时通过 docker service ls 查看其部署的 Stack 服务',
  countSummary: '· {servers} 个节点 · {services} 个服务',

  loadingAria: '正在加载 Docker Stack 服务',
  loadingServices: '正在获取 Docker Stack 服务…',
  errTitle: '加载 Stack 节点失败',
  errConnect: '无法连接到服务器,请检查后端是否运行后重试',
  errLoadStatus: '加载 Stack 节点失败({status})',
  errLoadRetry: '加载 Stack 节点失败,请稍后重试',
  errServicesStatus: '获取 Stack 服务失败({status})',

  emptyTitle: '尚无 Docker Stack 部署节点',
  emptyDesc: '请先在「设置 › 服务器」把服务器类型设为「Docker Stack部署节点」。',

  nodeServices: 'Stack 服务',
  serviceCount: '{n} 个服务',
  noServices: '该节点暂无 Docker Stack 服务',
  terminal: '终端',

  colId: 'ID',
  colName: 'NAME',
  colMode: 'MODE',
  colReplicas: 'REPLICAS',
  colImage: 'IMAGE',
  colPorts: 'PORTS',
  emptyPorts: '—',
}
