// Makes the npm packages of a release from its archives:
//
//	node packaging/npm/build.mjs VERSION FOLDER_WITH_ARCHIVES OUTPUT_FOLDER
//
// The folder needs checksums.txt too. One package has the launcher, and one for
// each system has the program. Publish those first, and the launcher last. Do not
// publish packages that were made on Windows: their programs for macOS and Linux
// have lost the permission to run.
import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { chmodSync, cpSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const [version, from, out] = process.argv.slice(2);
if (!/^\d+\.\d+\.\d+(-[\w.-]+)?$/.test(version ?? '') || !from || !out) {
  console.error('Usage: node build.mjs VERSION FOLDER_WITH_ARCHIVES OUTPUT_FOLDER');
  process.exit(1);
}
if (existsSync(out)) throw new Error(`${out} is there already`);

const here = dirname(fileURLToPath(import.meta.url));
const sums = new Map(readFileSync(join(from, 'checksums.txt'), 'utf8').trim().split('\n')
  .map((line) => line.trim().split(/\s+/).reverse()));
const common = {
  version,
  license: 'MIT',
  homepage: 'https://github.com/Prateeks16/trafficmcp',
  repository: { type: 'git', url: 'git+https://github.com/Prateeks16/trafficmcp.git' },
};
const writePackage = (folder, content) =>
  writeFileSync(join(folder, 'package.json'), JSON.stringify(content, null, 2) + '\n');

const optionalDependencies = {};
for (const [os, goos] of [['win32', 'windows'], ['darwin', 'darwin'], ['linux', 'linux']]) {
  for (const [cpu, goarch] of [['x64', 'amd64'], ['arm64', 'arm64']]) {
    const windows = os === 'win32';
    const file = `trafficmcp_${version}_${goos}_${goarch}.${windows ? 'zip' : 'tar.gz'}`;
    const archive = resolve(from, file);
    const sum = createHash('sha256').update(readFileSync(archive)).digest('hex');
    if (sum !== sums.get(file)) throw new Error(`${file} does not match checksums.txt`);

    // In a scope, because npm takes many new packages with similar names for spam.
    const name = `@prateeks16/trafficmcp-${os}-${cpu}`;
    const folder = join(out, `trafficmcp-${os}-${cpu}`);
    const bin = join(folder, 'bin');
    mkdirSync(bin, { recursive: true });
    const program = windows ? 'trafficmcp.exe' : 'trafficmcp';
    const unpack = (into, ...files) => {
      if (windows && process.platform === 'linux') {
        execFileSync('unzip', ['-q', archive, ...files, '-d', into]);
      } else {
        // The tar of Windows and macOS reads zip files too, but not that of Git Bash.
        const tar = process.platform === 'win32' ? join(process.env.SystemRoot, 'System32', 'tar.exe') : 'tar';
        execFileSync(tar, ['-xf', archive, '-C', into, ...files]);
      }
    };
    unpack(bin, program);
    unpack(folder, 'LICENSE', 'THIRD_PARTY_NOTICES.txt');
    chmodSync(join(bin, program), 0o755);
    writeFileSync(join(folder, 'README.md'),
      `The ${os} ${cpu} program of [trafficmcp](https://www.npmjs.com/package/trafficmcp). Install that package instead.\n`);
    writePackage(folder, { name, description: `trafficmcp for ${os} ${cpu}`, ...common, os: [os], cpu: [cpu], files: ['bin', 'THIRD_PARTY_NOTICES.txt'] });
    optionalDependencies[name] = version;
  }
}

const main = join(out, 'trafficmcp');
cpSync(join(here, 'trafficmcp'), main, { recursive: true });
cpSync(join(here, '..', '..', 'LICENSE'), join(main, 'LICENSE'));
writePackage(main, {
  name: 'trafficmcp',
  mcpName: 'io.github.Prateeks16/trafficmcp', // as in server.json, for the MCP registry
  description: 'HTTP and HTTPS debugging proxy for you and your coding agent',
  keywords: ['proxy', 'debugging', 'http', 'https', 'mcp', 'mitm', 'har'],
  ...common,
  bin: { trafficmcp: 'bin/trafficmcp.js' },
  files: ['bin'],
  engines: { node: '>=18' },
  optionalDependencies,
});
console.log(`7 packages of ${version} are in ${out}`);
