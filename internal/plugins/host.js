// Trusted worker bootstrap. The only native callbacks accept simple values.
(function (native, schedule, cancel, input) {
  'use strict';
  const { parse, stringify } = JSON;
  const { operation, url, file, event, locale } = parse(input);
  const own = Function.call.bind(Object.prototype.hasOwnProperty);
  function call(key, ...args) {
    const result = native(key, stringify(args));
    if (!result) throw new Error('DownPlus API request failed');
    return parse(result);
  }
  class URL {
    constructor(raw, base = '') {
      const { params, ...fields } = call('url', String(raw), String(base));
      Object.assign(this, fields);
      const all = k => own(params, k) ? params[k].slice() : [];
      this.searchParams = Object.freeze({
        getAll: all, has: k => own(params, k),
        get: k => own(params, k) ? params[k][0] : null,
      });
      Object.freeze(this);
    }
    toString() { return this.href; }
  }
  const getText = async url => call('http', String(url));
  globalThis.URL = URL;
  globalThis.fetch = async url => {
    const body = await getText(url);
    return { ok: true, text: async () => body, json: async () => parse(body) };
  };
  globalThis.setTimeout = (callback, delay = 0) => schedule(callback, delay);
  globalThis.clearTimeout = id => cancel(id);
  const ctx = Object.freeze({
    http: { getText, getJSON: async url => parse(await getText(url)) },
    html: { text: html => call('text', html), links: html => call('links', html) },
    xml: { values: (xml, key) => call('xml', xml, key) },
    storage: {
      get: key => call('read', key), set: (key, value) => call('write', key, value),
      delete: key => call('delete', key),
    },
    settings: { get: key => call('setting', key) },
    media: { inspect: name => call('media', name) },
    i18n: { locale, t: key => call('translation', key) },
    log: { info: code => call('info', code), warn: code => call('warn', code) },
    task: { submit: item => call('task', stringify(item)) },
    ui: { message: text => call('message', text) },
  });
  const sdk = Object.freeze({ definePlugin: plugin => plugin });
  function require(name) {
    if (name !== '@downplus/sdk') throw new Error('Unsupported module');
    return sdk;
  }
  return async function run(load) {
    const module = { exports: {} };
    load(require, module, module.exports);
    const plugin = module.exports.default || module.exports;
    if (!own(plugin, operation) || typeof plugin[operation] !== 'function') throw new Error('Missing entry');
    const result = await plugin[operation](ctx, url ? new URL(url) : file || event);
    return stringify(result === undefined ? null : result);
  };
})
