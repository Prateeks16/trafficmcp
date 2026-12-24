// Tests for web/ui/network-form.js. TestScripts in web_test.go runs them.
import assert from 'node:assert/strict';
import test from 'node:test';
import { noticeOf, settingsOf, valuesOf } from '../ui/network-form.js';

const values = { preset: 'custom', hosts: 'a.test, *.b.test  c.test,', delay_ms: ' 300 ', down_kbps: '1000', up_kbps: '' };

test('settings come out of the form as they went in', () => {
  const settings = settingsOf(values);
  assert.deepEqual(settings, { preset: 'custom', hosts: ['a.test', '*.b.test', 'c.test'], delay_ms: 300, down_kbps: 1000, up_kbps: 0 });
  assert.deepEqual(settingsOf(valuesOf(settings)), settings);
  assert.equal(valuesOf({ preset: '', delay_ms: 0, down_kbps: 0, up_kbps: 0, hosts: null }).hosts, '');
});

test('a preset has no numbers of its own', () => {
  assert.deepEqual(settingsOf({ ...values, preset: '3g', delay_ms: 'nonsense', hosts: '' }), { preset: '3g', hosts: [] });
});

test('a mistake names the field', () => {
  assert.throws(() => settingsOf({ ...values, down_kbps: '1.5' }), /whole number as the download speed/);
  assert.throws(() => settingsOf({ ...values, delay_ms: '-3' }), /as the delay/);
});

test('the notice says for which hosts', () => {
  assert.equal(noticeOf({ preset: '', name: 'Off', hosts: ['a.test'] }), '');
  assert.equal(noticeOf({ preset: 'offline', name: 'Offline', hosts: null }), 'Simulated network: Offline');
  assert.equal(noticeOf({ preset: '3g', name: '3G', hosts: ['a.test'] }), 'Simulated network: 3G, only for a.test');
  assert.equal(noticeOf({ preset: '3g', name: '3G', hosts: ['a.test', 'b', 'c'] }), 'Simulated network: 3G, only for a.test and 2 more');
});
