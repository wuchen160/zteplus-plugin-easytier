(function () {
  'use strict';

  var dirty = false;
  var loaded = false;

  function byId(id) {
    return document.getElementById(id);
  }

  // Keep API paths RELATIVE: the ZTEPlus console embeds this page behind
  // /api/v1/rpkg-ui/<id>/ (reverse proxy); absolute '/api/...' would hit the
  // console origin instead of this plugin. Works for direct access too.
  function api(path, options) {
    var opts = options || {};
    var headers = { Accept: 'application/json' };
    if (opts.body) {
      headers['Content-Type'] = 'application/json';
    }
    return fetch(path, {
      method: opts.method || 'GET',
      headers: headers,
      body: opts.body ? JSON.stringify(opts.body) : undefined,
      cache: 'no-store'
    }).then(function (resp) {
      return resp.text().then(function (text) {
        var data = {};
        if (text) {
          try { data = JSON.parse(text); } catch (e) { data = { error: text }; }
        }
        if (!resp.ok) {
          throw new Error(data.error || ('HTTP ' + resp.status));
        }
        return data;
      });
    });
  }

  function notice(text, tone) {
    var el = byId('notice');
    if (!text) {
      el.hidden = true;
      el.textContent = '';
      return;
    }
    el.hidden = false;
    el.textContent = text;
    el.className = tone === 'error' ? 'et-hint' : 'et-hint et-notice';
  }

  function setText(id, text) {
    byId(id).textContent = text;
  }

  function joinLines(list) {
    return (list || []).join('\n');
  }

  function fillForm(s) {
    byId('opt-instance').value = s.instance_name || '';
    byId('opt-hostname').value = s.hostname || '';
    byId('opt-network-name').value = s.network_name || '';
    var secret = byId('opt-network-secret');
    secret.value = '';
    secret.placeholder = s.network_secret_set ? '已设置，留空表示保持不变' : '请输入与对端一致的网络密钥';
    byId('opt-ipv4').value = s.ipv4 || '';
    byId('opt-dhcp').checked = !!s.dhcp;
    byId('opt-ipv4').disabled = !!s.dhcp;
    byId('opt-mtu').value = s.mtu || 1380;
    byId('opt-listeners').value = joinLines(s.listeners);
    byId('opt-peers').value = joinLines(s.peers);
    byId('opt-proxy-cidrs').value = joinLines(s.proxy_cidrs);
    byId('opt-exit-nodes').value = joinLines(s.exit_nodes);
    byId('opt-exit-node').checked = !!s.enable_exit_node;
    byId('opt-private-mode').checked = !!s.private_mode;
    byId('opt-latency-first').checked = !!s.latency_first;
    byId('opt-disable-p2p').checked = !!s.disable_p2p;
    loaded = true;
    dirty = false;
  }

  function splitField(id) {
    var raw = byId(id).value || '';
    return raw.split(/[\n,]+/).map(function (x) {
      return x.trim();
    }).filter(Boolean);
  }

  function collectForm() {
    return {
      instance_name: byId('opt-instance').value.trim(),
      hostname: byId('opt-hostname').value.trim(),
      network_name: byId('opt-network-name').value.trim(),
      network_secret: byId('opt-network-secret').value,
      ipv4: byId('opt-ipv4').value.trim(),
      dhcp: byId('opt-dhcp').checked,
      mtu: parseInt(byId('opt-mtu').value, 10) || 0,
      listeners: splitField('opt-listeners'),
      peers: splitField('opt-peers'),
      proxy_cidrs: splitField('opt-proxy-cidrs'),
      exit_nodes: splitField('opt-exit-nodes'),
      enable_exit_node: byId('opt-exit-node').checked,
      private_mode: byId('opt-private-mode').checked,
      latency_first: byId('opt-latency-first').checked,
      disable_p2p: byId('opt-disable-p2p').checked
    };
  }

  function renderStatus(st) {
    var badge = byId('state-badge');
    if (st.running) {
      badge.textContent = '运行中';
      badge.className = 'badge blue';
    } else if (!st.config_ready) {
      badge.textContent = '待配置';
      badge.className = 'badge muted';
    } else {
      badge.textContent = '已停止';
      badge.className = 'badge amber';
    }

    var s = st.settings || {};
    setText('metric-ip', s.dhcp ? 'DHCP 自动获取' : (s.ipv4 || '-'));
    setText('metric-net', s.network_name || '-');
    var peers = s.peers || [];
    setText('metric-peers', peers.length ? (peers.length + ' 个引导节点') : '未配置');
    setText('metric-tun', st.tun_present ? (st.dev_name + ' 已创建') : '未创建');
    setText('core-version', st.core_version || (st.core_present ? '已内置' : '核心缺失'));

    var box = byId('error-box');
    if (st.last_error) {
      box.hidden = false;
      box.textContent = '核心状态：' + st.last_error;
    } else if (!st.core_present) {
      box.hidden = false;
      box.textContent = '未找到 easytier-core，请使用包含核心的完整版插件包。';
    } else {
      box.hidden = true;
      box.textContent = '';
    }

    if (!loaded || !dirty) {
      fillForm(s);
    }
  }

  function refresh() {
    return api('api/status').then(renderStatus).catch(function (err) {
      notice('读取状态失败：' + err.message, 'error');
    });
  }

  function loadLogs() {
    var pre = byId('logs-pre');
    return api('api/logs').then(function (data) {
      pre.textContent = (data.logs || '').trim() || '暂无日志输出';
    }).catch(function (err) {
      pre.textContent = '读取日志失败：' + err.message;
    });
  }

  function onSubmit(ev) {
    ev.preventDefault();
    var payload = collectForm();
    api('api/settings', { method: 'PUT', body: payload }).then(function (data) {
      loaded = false;
      dirty = false;
      if (data.settings) {
        fillForm(data.settings);
      }
      notice('已保存，EasyTier 核心正在按新配置重启。', 'ok');
      return refresh();
    }).catch(function (err) {
      notice('保存失败：' + err.message, 'error');
    });
  }

  document.addEventListener('DOMContentLoaded', function () {
    var form = byId('settings-form');
    var details = byId('logs-details');

    function loadIfOpen() {
      if (details.open) {
        loadLogs();
      }
    }

    form.addEventListener('submit', onSubmit);
    form.addEventListener('input', function () { dirty = true; });
    form.addEventListener('change', function () { dirty = true; });

    byId('btn-refresh').addEventListener('click', function () {
      dirty = false;
      refresh().then(loadIfOpen);
    });
    byId('btn-restart').addEventListener('click', function () {
      notice('正在发送重启请求...', 'ok');
      api('api/restart', { method: 'POST' }).then(function () {
        notice('已请求重启核心。', 'ok');
        setTimeout(refresh, 800);
      }).catch(function (err) {
        notice('重启失败：' + err.message, 'error');
      });
    });
    byId('btn-refresh-logs').addEventListener('click', loadLogs);
    byId('opt-dhcp').addEventListener('change', function () {
      var on = byId('opt-dhcp').checked;
      byId('opt-ipv4').disabled = on;
      if (on) { byId('opt-ipv4').value = ''; }
    });
    details.addEventListener('toggle', function () {
      if (details.open) {
        loadLogs();
      }
    });

    refresh();
    setInterval(function () {
      if (!dirty) {
        refresh().then(loadIfOpen);
      }
    }, 5000);
  });
})();