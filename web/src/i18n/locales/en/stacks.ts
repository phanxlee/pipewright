export default {
  title: 'Stack',
  subtitle: 'Inspect Docker Stack services on every "Docker Stack Node" server via docker service ls when the page loads',
  countSummary: '· {servers} node(s) · {services} service(s)',

  loadingAria: 'Loading Docker Stack services',
  loadingServices: 'Loading Docker Stack services…',
  errTitle: 'Failed to load Stack nodes',
  errConnect: 'Cannot connect to the server. Check that the backend is running and try again.',
  errLoadStatus: 'Failed to load Stack nodes ({status})',
  errLoadRetry: 'Failed to load Stack nodes. Please try again later.',
  errServicesStatus: 'Failed to load Stack services ({status})',

  emptyTitle: 'No Docker Stack nodes yet',
  emptyDesc: 'Set a server type to "Docker Stack Node" under "Settings › Servers" first.',

  nodeServices: 'Stack services',
  serviceCount: '{n} service(s)',
  noServices: 'No Docker Stack services on this node',
  terminal: 'Terminal',

  colId: 'ID',
  colName: 'NAME',
  colMode: 'MODE',
  colReplicas: 'REPLICAS',
  colImage: 'IMAGE',
  colPorts: 'PORTS',
  emptyPorts: '—',
}
