// Canonical names only. Aliases and dated provider versions are folded by Core.
export const meteredTools = ['image_generation', 'web_search', 'file_search', 'web_fetch', 'code_interpreter', 'mcp'];
export const toolNames = [...meteredTools, 'function', 'custom', 'computer', 'code_execution', 'tool_search', 'namespace'];
export const toolLabel: Record<string, string> = {
  image_generation: '图片生成', web_search: '联网搜索', file_search: '文件搜索', web_fetch: '网页抓取',
  code_interpreter: '代码解释器', mcp: '远程 MCP', function: '函数', custom: '自定义工具',
  computer: '计算机操作', code_execution: '代码执行', tool_search: '工具搜索', namespace: '命名空间',
};

export function groupTools(operations?: Record<string, boolean>) {
  const restrictions: Record<string, string> = {};
  for (const [key, enabled] of Object.entries(operations ?? {})) {
    const match = /^tools\.(strip|deny)\.([a-z][a-z0-9_]*)$/.exec(key);
    if (enabled && match) restrictions[match[2]!] = match[1]!;
  }
  return restrictions;
}

export function groupOperations(images: boolean, tools: Record<string, string>): Record<string, boolean> {
  const operations: Record<string, boolean> = {};
  if (images) {
    operations['images.generate'] = true;
    operations['images.edit'] = true;
  }
  for (const [name, action] of Object.entries(tools)) {
    if (action === 'strip' || action === 'deny') operations[`tools.${action}.${name}`] = true;
  }
  return operations;
}
