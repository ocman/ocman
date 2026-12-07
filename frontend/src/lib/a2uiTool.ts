import { mcpToolLabel } from './mcpToolLabel';
import { parseToolTime } from './threadHelpers';

export function isA2UIToolResult(toolName: string, argsText = ''): boolean {
  argsText = parseToolTime(argsText)?.strippedArgs ?? argsText;
  const newline = argsText.indexOf('\n');
  if ((newline < 0 ? argsText : argsText.slice(0, newline)) !== 'completed') return false;
  return /^(?:mcp_+)?ocman_+render_ui$/.test(toolName) ||
    mcpToolLabel(toolName, argsText.slice(newline + 1)) === 'MCP ocman.render_ui';
}
