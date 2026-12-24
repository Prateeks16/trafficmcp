// Turns the settings of the simulated network into the values of its form, and
// back. Nothing in here touches the page, so web/testdata can test it alone.

export const own = 'custom'; // the choice for numbers of the user

const fields = { delay_ms: 'delay', down_kbps: 'download speed', up_kbps: 'upload speed' };

// valuesOf returns what the form shows for the settings that the server has.
export function valuesOf(settings) {
  return {
    preset: settings.preset,
    hosts: (settings.hosts ?? []).join(', '),
    delay_ms: String(settings.delay_ms),
    down_kbps: String(settings.down_kbps),
    up_kbps: String(settings.up_kbps),
  };
}

// settingsOf makes the settings for these values. It throws if a number cannot be
// read; the server finds all other mistakes.
export function settingsOf(values) {
  const settings = {
    preset: values.preset,
    hosts: values.hosts.split(/[\s,]+/).filter(Boolean),
  };
  if (values.preset !== own) return settings; // the server knows the numbers
  for (const [field, name] of Object.entries(fields)) {
    const text = values[field].trim() || '0';
    if (!/^\d{1,9}$/.test(text)) throw new Error(`Write a whole number as the ${name}.`);
    settings[field] = Number(text);
  }
  return settings;
}

// noticeOf says what is slow, for the line that is in view while the network is on.
export function noticeOf({ preset, name, hosts }) {
  if (!preset) return '';
  const [first, ...others] = hosts ?? [];
  const more = others.length > 0 ? ` and ${others.length} more` : '';
  return `Simulated network: ${name}${first ? `, only for ${first}${more}` : ''}`;
}
