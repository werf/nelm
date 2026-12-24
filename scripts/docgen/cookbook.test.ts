import assert from 'node:assert/strict';
import { mkdtempSync, mkdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test, type TestContext } from 'node:test';
import { generate } from './cookbook.ts';

function fixture(t: TestContext, source: string) {
  const root = mkdtempSync(join(tmpdir(), 'cookbook-'));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const dir = join(root, 'docs-src/cookbook/test');
  mkdirSync(join(dir, 'examples'), { recursive: true });
  writeFileSync(join(dir, 'problem.json'), JSON.stringify({ symptom: 'Error output', topics: ['Releases'] }));
  writeFileSync(join(dir, 'index.en.mdoc'), `# Test recipe\n\n${source}\n`);
  return { root, dir, page: join(root, 'cookbook/test/README.md') };
}

test('GitHub output keeps literal code, including nested examples and Markdoc syntax', t => {
  const { root, dir, page } = fixture(t, [
    '{% warning %}', 'Use **Nelm**.', '{% /warning %}', '',
    '{% details title="Try it" %}', '{% partial file="steps.mdoc" /%}', '{% /details %}', '',
    '```sh', 'echo "{% $version %}"', '```',
  ].join('\n'));
  writeFileSync(join(dir, 'steps.mdoc'), '{% example src="./examples/cmd.sh" /%}\n');
  writeFileSync(join(dir, 'examples/cmd.sh'), 'echo "{{ .Release.Name }}"\n');
  generate(root, false);
  const text = readFileSync(page, 'utf8');
  assert.match(text, /> \[!WARNING\]\n> Use \*\*Nelm\*\*\./);
  assert.match(text, /<details>\s*<summary>Try it<\/summary>\s*```sh\necho "{{ .Release.Name }}"\n```\s*<\/details>/);
  assert.ok(text.includes('echo "{% $version %}"'));
  assert.ok(readFileSync(join(root, 'cookbook/README.md'), 'utf8').includes('[Test recipe](test/README.md)'));
  generate(root, true);
  writeFileSync(join(dir, 'examples/cmd.sh'), 'changed\n');
  assert.throws(() => generate(root, true), /stale/i);
  assert.equal(readFileSync(page, 'utf8'), text);
});

test('reject missing, cyclic and unsafe includes before writing output', t => {
  const { root, dir, page } = fixture(t, '{% partial file="steps.mdoc" /%}');
  symlinkSync(join(root, 'private.sh'), join(dir, 'examples/link.sh'));
  writeFileSync(join(root, 'private.sh'), 'secret');
  for (const body of [
    '{% partial file="steps.mdoc" /%}', '{% partial file="missing.mdoc" /%}',
    '{% example src="../../../private.sh" /%}', '{% example src="examples/link.sh" /%}',
    '{% example src=$path /%}', '{% example /%}', '{% typo /%}', '{% warning %}',
    '{% if true %}\ncontent\n{% /if %}', 'inline {% example src="examples/no.sh" /%}',
    '[broken](not-here.md)',
  ]) {
    writeFileSync(join(dir, 'steps.mdoc'), body);
    assert.throws(() => generate(root, false), Error, body);
    assert.throws(() => readFileSync(page));
  }
});

test('chart setup is generated from real files, with quoted heredocs', t => {
  const { root, dir, page } = fixture(t, '{% chart src="examples/demo" /%}');
  const chart = join(dir, 'examples/demo');
  mkdirSync(chart);
  writeFileSync(join(chart, 'Chart.yaml'), 'name: test\n');
  writeFileSync(join(chart, 'values.yaml'), 'pieces: 1\n');
  generate(root, false);
  const setup = readFileSync(page, 'utf8');
  assert.ok(setup.includes("mkdir -p demo\n\ncat >demo/Chart.yaml <<'YAML'\nname: test\nYAML\n\ncat >demo/values.yaml <<'YAML'"));
  writeFileSync(join(chart, 'Chart.yaml'), 'YAML\n');
  assert.throws(() => generate(root, false));
});

test('reject malformed or multiline directives rather than publishing raw source', t => {
  const { root, dir } = fixture(t, '');
  writeFileSync(join(dir, 'examples/cmd.sh'), 'true\n');
  for (const tag of ['{% example src="examples/cmd.sh" /%', '{% example\n src="examples/cmd.sh" /%}']) {
    writeFileSync(join(dir, 'index.en.mdoc'), `# Recipe\n\n${tag}\n`);
    assert.throws(() => generate(root, false));
  }
});

test('stale files inside generated recipe directories do not pass validation', t => {
  const { root } = fixture(t, 'Text');
  generate(root, false);
  writeFileSync(join(root, 'cookbook/test/obsolete.md'), 'Old article');
  assert.throws(() => generate(root, true), /stale/i);
});

test('STYLE.md is for contributors, not a recipe', t => {
  const { root } = fixture(t, 'Text');
  const sources = join(root, 'docs-src/cookbook');
  const style = join(sources, 'STYLE.md');
  writeFileSync(style, '# Writing guides\n');
  generate(root, false);
  generate(root, true);
  assert.doesNotMatch(readFileSync(join(root, 'cookbook/README.md'), 'utf8'), /STYLE|Writing guides/);
  rmSync(style);
  mkdirSync(style);
  assert.throws(() => generate(root, true), /Invalid recipe ID: STYLE.md/);
});
