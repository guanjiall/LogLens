// 可折叠交互式 JSON 树组件：支持节点展开/收起、类型高亮与单节点一键复制

import { useState } from 'react';
import { copyTextToClipboard, isPlainObject } from '../utils/logDetail.ts';

interface JsonTreeViewProps {
  data: unknown;
  defaultExpandedDepth?: number;
}

interface JsonNodeProps {
  nodeKey?: string;
  value: unknown;
  depth: number;
  defaultExpandedDepth: number;
  copiedPath: string | null;
  path: string;
  onCopy: (path: string, value: unknown) => void;
}

// 格式化用于复制的节点文本（字符串去引号，对象/数组格式化为缩进 JSON）
function serializeForCopy(value: unknown): string {
  if (typeof value === 'string') {
    return value;
  }
  if (value === null || value === undefined) {
    return String(value);
  }
  if (typeof value === 'number' || typeof value === 'boolean') {
    return String(value);
  }
  return JSON.stringify(value, null, 2);
}

function JsonNode({
  nodeKey,
  value,
  depth,
  defaultExpandedDepth,
  copiedPath,
  path,
  onCopy,
}: JsonNodeProps) {
  const isArr = Array.isArray(value);
  const isObj = isPlainObject(value);
  const isExpandable = isArr || isObj;
  const entries: Array<[string, unknown]> = isArr
    ? value.map((item, idx) => [String(idx), item])
    : isObj
      ? Object.entries(value)
      : [];

  const [expanded, setExpanded] = useState(() => depth < defaultExpandedDepth);
  const isCopied = copiedPath === path;

  if (!isExpandable) {
    let valClass = 'json-val-other';
    let display = String(value);
    if (typeof value === 'string') {
      valClass = value.includes('***') ? 'json-val-masked' : 'json-val-string';
      display = JSON.stringify(value);
    } else if (typeof value === 'number') {
      valClass = 'json-val-number';
    } else if (typeof value === 'boolean') {
      valClass = 'json-val-boolean';
    } else if (value === null) {
      valClass = 'json-val-null';
      display = 'null';
    }

    return (
      <div className="json-tree-row">
        <span className="json-toggle-spacer" aria-hidden="true" />
        {nodeKey !== undefined && (
          <>
            <span className="json-key">{nodeKey}</span>
            <span className="json-colon">: </span>
          </>
        )}
        <span className={`json-val ${valClass}`}>{display}</span>
        <button
          type="button"
          className={`json-copy-btn ${isCopied ? 'copied' : ''}`}
          onClick={() => onCopy(path, value)}
          title="复制该字段值"
        >
          {isCopied ? '已复制' : '复制'}
        </button>
      </div>
    );
  }

  const openBracket = isArr ? '[' : '{';
  const closeBracket = isArr ? ']' : '}';
  const isEmpty = entries.length === 0;

  return (
    <div className="json-tree-branch">
      <div className="json-tree-row">
        {isEmpty ? (
          <span className="json-toggle-spacer" aria-hidden="true" />
        ) : (
          <button
            type="button"
            className="json-toggle-btn"
            onClick={() => setExpanded((prev) => !prev)}
            aria-expanded={expanded}
            aria-label={expanded ? '收起节点' : '展开节点'}
          >
            {expanded ? '▾' : '▸'}
          </button>
        )}

        {nodeKey !== undefined && (
          <>
            <span className="json-key">{nodeKey}</span>
            <span className="json-colon">: </span>
          </>
        )}

        <span className="json-bracket">{openBracket}</span>
        {isEmpty ? (
          <span className="json-bracket">{closeBracket}</span>
        ) : !expanded ? (
          <>
            <button
              type="button"
              className="json-collapsed-summary"
              onClick={() => setExpanded(true)}
            >
              {isArr ? `${entries.length} 项` : `${entries.length} 个字段`}
            </button>
            <span className="json-bracket">{closeBracket}</span>
          </>
        ) : (
          <span className="json-branch-meta">
            {isArr ? `${entries.length} 项` : `${entries.length} 个字段`}
          </span>
        )}

        <button
          type="button"
          className={`json-copy-btn ${isCopied ? 'copied' : ''}`}
          onClick={() => onCopy(path, value)}
          title="复制该节点 JSON"
        >
          {isCopied ? '已复制' : '复制'}
        </button>
      </div>

      {!isEmpty && expanded && (
        <div className="json-tree-children">
          {entries.map(([childKey, childVal]) => (
            <JsonNode
              key={childKey}
              nodeKey={childKey}
              value={childVal}
              depth={depth + 1}
              defaultExpandedDepth={defaultExpandedDepth}
              copiedPath={copiedPath}
              path={`${path}.${childKey}`}
              onCopy={onCopy}
            />
          ))}
          <div className="json-tree-close-row">
            <span className="json-bracket">{closeBracket}</span>
          </div>
        </div>
      )}
    </div>
  );
}

export function JsonTreeView({ data, defaultExpandedDepth = 3 }: JsonTreeViewProps) {
  const [copiedPath, setCopiedPath] = useState<string | null>(null);

  const handleCopy = (path: string, value: unknown) => {
    void copyTextToClipboard(serializeForCopy(value)).then((ok) => {
      if (!ok) {
        return;
      }
      setCopiedPath(path);
      window.setTimeout(() => {
        setCopiedPath((prev) => (prev === path ? null : prev));
      }, 1400);
    });
  };

  return (
    <div className="json-tree mono">
      <JsonNode
        value={data}
        depth={0}
        defaultExpandedDepth={defaultExpandedDepth}
        copiedPath={copiedPath}
        path="$"
        onCopy={handleCopy}
      />
    </div>
  );
}
