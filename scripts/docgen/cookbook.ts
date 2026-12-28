import { existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, realpathSync, writeFileSync } from 'node:fs';
import { basename, dirname, join, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import Markdoc, { type Config } from '@markdoc/markdoc';

const required = { type: String, required: true };
const tags = {
  warning: {},
  details: { attributes: { title: required } },
  example: { attributes: { src: required } },
  chart: { attributes: { src: required } },
  partial: { attributes: { file: required } },
} satisfies Config['tags'];

function localPath(root: string, dir: string, name: string) {
  const path = resolve(dir, name);
  if (!name || !/^[\w./-]+$/.test(name) || name.startsWith('/') || name.split('/').includes('..') ||
      !path.startsWith(root + sep) || realpathSync(path) !== path) {
    throw new Error(`Unsafe include: ${name}`);
  }
  return path;
}

function shell(text: string) {
  if (!text.endsWith('\n') || text.includes('```')) throw new Error('Invalid shell example or missing final newline');
  return '```sh\n' + text + '```';
}

function chartSetup(chart: string) {
  if (!/^[a-zA-Z0-9][\w.-]*$/.test(basename(chart))) throw new Error(`Unsafe chart name: ${chart}`);
  const files = readdirSync(chart, { recursive: true, withFileTypes: true });
  const names = files.map(file => {
    if (file.isSymbolicLink() || !/^[a-zA-Z0-9][\w.-]*$/.test(file.name)) {
      throw new Error(`Unsafe chart entry: ${file.name}`);
    }
    return relative(dirname(chart), join(file.parentPath, file.name));
  }).filter((_, i) => files[i].isFile()).sort();
  if (!names.includes(`${basename(chart)}/Chart.yaml`)) throw new Error(`Missing Chart.yaml in ${chart}`);
  const dirs = [...new Set(names.map(name => dirname(name)))];
  const lines = [`mkdir -p ${dirs.join(' ')}`];
  for (const name of names) {
    const text = readFileSync(join(dirname(chart), name), 'utf8');
    if (!text.endsWith('\n') || /^YAML$/m.test(text)) throw new Error(`Unsafe heredoc: ${name}`);
    lines.push(`cat >${name} <<'YAML'\n${text}YAML`);
  }
  return shell(lines.join('\n\n') + '\n');
}

function render(root: string, file: string, ancestors: string[] = []): string {
  if (ancestors.includes(file)) throw new Error(`Cyclic partial: ${file}`);
  const source = readFileSync(file, 'utf8');
  const tokens = new Markdoc.Tokenizer().tokenize(source);
  // Markdoc normally interprets even tags inside fenced code.
  for (const token of tokens) if (token.type === 'fence') token.children = [];
  const doc = Markdoc.parse(tokens);
  const [issue] = Markdoc.validate(doc, { tags });
  if (issue) throw new Error(`${file}:${issue.lines[0] + 1}: ${issue.error.message}`);

  // Replace only component lines. Ordinary GitHub Markdown stays byte-for-byte intact.
  const lines = source.split('\n');
  for (const node of doc.walk()) {
    const attr = node.attributes;
    if ([...Markdoc.Ast.getAstValues(attr)].length) throw new Error(`${file}: dynamic expressions are not allowed`);
    if (node.type === 'link' || node.type === 'image') {
      const target = attr.href ?? attr.src;
      if (!target.startsWith('https://')) throw new Error(`${file}: expected an HTTPS link: ${target}`);
    }
    if (node.type === 'text' && attr.content.includes('{%')) throw new Error(`${file}: malformed directive`);
    if (node.type !== 'tag') continue;
    const [start, afterStart, end, afterEnd] = node.lines;
    if (afterStart !== start + 1 || (end !== undefined && afterEnd !== end + 1)) {
      throw new Error(`${file}:${start + 1}: use one line per directive`);
    }
    const tag = node.tag!;
    if (node.inline || !Object.hasOwn(tags, tag) || !lines[start].startsWith('{%')) {
      throw new Error(`${file}:${start + 1}: unsupported component ${tag}`);
    }
    if (tag === 'details' || tag === 'warning') {
      if (end === undefined) throw new Error(`${file}: ${tag} needs a body`);
      if (tag === 'details') {
        if (/[<>&\n]/.test(attr.title)) throw new Error(`${file}: expected plain summary text`);
        lines[start] = `<details>\n<summary>${attr.title}</summary>\n`;
        lines[end] = '\n</details>';
      } else {
        if (node.children.some(child => child.type !== 'paragraph')) throw new Error(`${file}: expected warning text`);
        lines[start] = '> [!WARNING]';
        for (let i = start + 1; i < end; i++) lines[i] = lines[i] ? `> ${lines[i]}` : '>';
        lines[end] = '';
      }
      continue;
    }
    if (end !== undefined) throw new Error(`${file}: ${tag} must be self-closing`);
    if (tag === 'partial') {
      const partial = localPath(root, dirname(file), attr.file);
      if (!partial.endsWith('.mdoc')) throw new Error(`Expected a Markdoc partial: ${partial}`);
      lines[start] = render(root, partial, [...ancestors, file]);
    } else {
      const path = localPath(join(root, 'examples'), dirname(file), attr.src);
      if (tag === 'example' && !path.endsWith('.sh')) throw new Error(`Expected a shell script: ${path}`);
      lines[start] = tag === 'chart' ? chartSetup(path) : shell(readFileSync(path, 'utf8'));
    }
  }
  return lines.join('\n').trimEnd();
}

export function generate(repo: string, check: boolean) {
  const root = realpathSync(repo);
  const sources = join(root, 'docs-src/cookbook');
  const output = join(root, 'cookbook');
  const pages = new Map<string, string>();
  const index = ['# Kubernetes deployment cookbook', ''];
  for (const id of readdirSync(sources).sort()) {
    if (id === 'STYLE.md' && lstatSync(join(sources, id)).isFile()) continue;
    if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(id)) throw new Error(`Invalid recipe ID: ${id}`);
    const dir = localPath(sources, sources, id);
    const meta = JSON.parse(readFileSync(localPath(dir, dir, 'problem.json'), 'utf8'));
    const text = render(dir, localPath(dir, dir, 'index.en.mdoc'));
    const title = /^# ([^\n]+)\n/.exec(text)?.[1];
    if (!title || !Array.isArray(meta.topics) || !meta.topics.length ||
        ![meta.symptom, ...meta.topics].every(v => typeof v === 'string' && v.trim() && !/[\n`]/.test(v))) {
      throw new Error(`${id}: expected a heading, symptom and topics`);
    }
    index.push(`## [${title}](${id}/README.md)`, '', `\`${meta.symptom}\``, '', `Topics: ${meta.topics.join(', ')}`, '');
    pages.set(id, text + '\n');
  }
  if (!pages.size) throw new Error('No cookbook recipes');
  if (existsSync(output)) {
    if (lstatSync(output).isSymbolicLink()) throw new Error(`Unsafe output: ${output}`);
    for (const entry of readdirSync(output)) {
      if (entry !== 'README.md' && !pages.has(entry)) throw new Error(`Stale cookbook entry: ${entry}`);
    }
  }
  pages.set('', index.join('\n'));
  for (const [id, text] of pages) {
    const target = join(output, id, 'README.md');
    const source = join('docs-src/cookbook', id);
    const result = `<!-- Generated from ${source} by task cookbook:generate -->\n\n${text}`;
    for (const path of [dirname(target), target]) {
      if (lstatSync(path, { throwIfNoEntry: false })?.isSymbolicLink()) throw new Error(`Unsafe output: ${path}`);
    }
    if (id && existsSync(dirname(target))) {
      for (const entry of readdirSync(dirname(target))) {
        if (entry !== 'README.md') throw new Error(`Stale cookbook entry: ${id}/${entry}`);
      }
    }
    if (check) {
      if (!existsSync(target) || readFileSync(target, 'utf8') !== result) {
        throw new Error(`Stale ${target}. Run task cookbook:generate.`);
      }
    } else {
      mkdirSync(dirname(target), { recursive: true });
      writeFileSync(target, result);
    }
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  generate(resolve(import.meta.dirname, '../..'), process.argv.includes('--check'));
}
