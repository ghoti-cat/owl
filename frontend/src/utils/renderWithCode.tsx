import { Fragment, type ReactNode } from 'react';
import { InlineCode } from '../components/MonoBadge';

export function renderWithCode(template: string, codeVars: Record<string, string>): ReactNode {
  const nodes: ReactNode[] = [];
  let cursor = 0;

  while (cursor < template.length) {
    const start = template.indexOf('{{', cursor);
    if (start < 0) {
      nodes.push(<Fragment key={`t-${cursor}`}>{template.slice(cursor)}</Fragment>);
      break;
    }
    const end = template.indexOf('}}', start + 2);
    if (end < 0) {
      nodes.push(<Fragment key={`t-${cursor}`}>{template.slice(cursor)}</Fragment>);
      break;
    }
    if (start > cursor) {
      nodes.push(<Fragment key={`t-${cursor}`}>{template.slice(cursor, start)}</Fragment>);
    }
    const varName = template.slice(start + 2, end);
    if (Object.hasOwn(codeVars, varName)) {
      nodes.push(<InlineCode key={`c-${start}`} value={codeVars[varName] ?? ''} padded />);
    } else {
      nodes.push(<Fragment key={`u-${start}`}>{template.slice(start, end + 2)}</Fragment>);
    }
    cursor = end + 2;
  }

  return nodes;
}
