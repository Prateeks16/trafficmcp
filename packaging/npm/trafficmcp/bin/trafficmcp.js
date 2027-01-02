#!/usr/bin/env node
// Starts the trafficmcp program for this system. npm installs only the package
// that fits, because each one names its system and processor.
'use strict';

const { spawn } = require('node:child_process');

const name = `trafficmcp-${process.platform}-${process.arch}`;
let program;
try {
  program = require.resolve(`${name}/bin/trafficmcp${process.platform === 'win32' ? '.exe' : ''}`);
} catch {
  console.error(
    `trafficmcp: the package ${name} is missing. Either there is none for this system, or npm ran ` +
    'without optional dependencies.\nOther ways to install: https://github.com/Prateeks16/trafficmcp#install');
  process.exit(1);
}

const child = spawn(program, process.argv.slice(2), { stdio: 'inherit' });
// A terminal sends Ctrl-C to both. Wait for the program, which has to clean up.
process.on('SIGINT', () => {});
for (const signal of ['SIGTERM', 'SIGHUP']) {
  process.on(signal, () => child.kill(signal));
}
child.on('error', (err) => {
  console.error(`trafficmcp: cannot start ${program}: ${err.message}`);
  process.exit(1);
});
child.on('exit', (code, signal) => {
  if (!signal) process.exit(code);
  process.removeAllListeners(signal);
  process.kill(process.pid, signal);
});
