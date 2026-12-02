#!/usr/bin/env node
/**
 * One-off patch: device metric history strings (Metrics tab charts).
 *
 *   node web-nodejs/scripts/patch-metrics-history-i18n.js
 */
'use strict';

const fs = require('fs');
const path = require('path');

const LANG_DIR = path.join(__dirname, '..', 'lang');

const KEYS = [
    'device_detail.section_metrics_history',
    'device_detail.metrics_history_empty',
    'device_detail.metrics_now',
    'device_detail.metrics_avg',
    'device_detail.metrics_peak',
    'device_detail.metrics_samples',
];

const V = {
    en: ['History', 'No samples yet — the device reports metrics on its next heartbeat.', 'now', 'avg', 'peak', 'samples'],
    pl: ['Historia', 'Brak próbek — urządzenie wyśle metryki przy następnym heartbeacie.', 'teraz', 'śr.', 'szczyt', 'próbek'],
    de: ['Verlauf', 'Noch keine Messwerte — das Gerät meldet sie beim nächsten Heartbeat.', 'jetzt', 'Ø', 'Spitze', 'Messwerte'],
    es: ['Historial', 'Aún no hay muestras: el equipo las enviará en su próximo latido.', 'ahora', 'med.', 'máx.', 'muestras'],
    fr: ['Historique', 'Aucun échantillon pour l’instant — l’appareil les enverra au prochain battement.', 'actuel', 'moy.', 'pic', 'échantillons'],
    it: ['Cronologia', 'Nessun campione: il dispositivo li invierà al prossimo battito.', 'ora', 'media', 'picco', 'campioni'],
    nl: ['Geschiedenis', 'Nog geen metingen — het apparaat stuurt ze bij de volgende heartbeat.', 'nu', 'gem.', 'piek', 'metingen'],
    sv: ['Historik', 'Inga mätvärden än — enheten skickar dem vid nästa hjärtslag.', 'nu', 'snitt', 'topp', 'mätvärden'],
    da: ['Historik', 'Ingen målinger endnu — enheden sender dem ved næste heartbeat.', 'nu', 'gns.', 'top', 'målinger'],
    nb: ['Historikk', 'Ingen målinger ennå — enheten sender dem ved neste hjerteslag.', 'nå', 'snitt', 'topp', 'målinger'],
    fi: ['Historia', 'Ei vielä mittauksia — laite lähettää ne seuraavassa sykkeessä.', 'nyt', 'ka.', 'huippu', 'mittausta'],
    cs: ['Historie', 'Zatím žádná měření — zařízení je odešle při dalším heartbeatu.', 'nyní', 'prům.', 'max.', 'měření'],
    hu: ['Előzmények', 'Még nincs minta — az eszköz a következő szívverésnél küldi.', 'most', 'átl.', 'csúcs', 'minta'],
    ro: ['Istoric', 'Încă nu există eșantioane — dispozitivul le trimite la următorul bătăi.', 'acum', 'med.', 'vârf', 'eșantioane'],
    pt: ['Histórico', 'Ainda sem amostras — o dispositivo envia no próximo batimento.', 'agora', 'méd.', 'pico', 'amostras'],
    tr: ['Geçmiş', 'Henüz örnek yok — cihaz bir sonraki kalp atışında gönderir.', 'şimdi', 'ort.', 'tepe', 'örnek'],
    uk: ['Історія', 'Ще немає вимірювань — пристрій надішле їх під час наступного сигналу.', 'зараз', 'сер.', 'пік', 'вимірювань'],
    ar: ['السجل', 'لا توجد قياسات بعد — سيرسلها الجهاز في النبضة التالية.', 'الآن', 'المتوسط', 'الأعلى', 'قياسات'],
    hi: ['इतिहास', 'अभी कोई नमूना नहीं — डिवाइस अगली हार्टबीट पर भेजेगा।', 'अभी', 'औसत', 'शिखर', 'नमूने'],
    id: ['Riwayat', 'Belum ada sampel — perangkat mengirimnya pada heartbeat berikutnya.', 'sekarang', 'rata', 'puncak', 'sampel'],
    ja: ['履歴', 'まだサンプルがありません。次回のハートビートで送信されます。', '現在', '平均', '最大', 'サンプル'],
    ko: ['기록', '아직 샘플이 없습니다. 다음 하트비트에서 전송됩니다.', '현재', '평균', '최고', '샘플'],
    zh: ['历史', '尚无采样 — 设备将在下次心跳时上报。', '当前', '平均', '峰值', '采样'],
    'zh-TW': ['歷史', '尚無取樣 — 裝置將於下次心跳時回報。', '目前', '平均', '峰值', '取樣'],
    vi: ['Lịch sử', 'Chưa có mẫu — thiết bị sẽ gửi ở nhịp tim tiếp theo.', 'hiện tại', 'tb', 'cao nhất', 'mẫu'],
    th: ['ประวัติ', 'ยังไม่มีตัวอย่าง — อุปกรณ์จะส่งในฮาร์ตบีตถัดไป', 'ตอนนี้', 'เฉลี่ย', 'สูงสุด', 'ตัวอย่าง'],
};

const files = fs.readdirSync(LANG_DIR).filter((f) => f.endsWith('.json'));

function setPath(obj, dotted, value) {
    const parts = String(dotted).split('.');
    let node = obj;
    for (let i = 0; i < parts.length - 1; i++) {
        const part = parts[i];
        if (part === '__proto__' || part === 'constructor' || part === 'prototype') return;
        const current = Object.prototype.hasOwnProperty.call(node, part) ? node[part] : undefined;
        if (!current || typeof current !== 'object') node[part] = {};
        node = node[part];
    }
    const last = parts[parts.length - 1];
    if (last === '__proto__' || last === 'constructor' || last === 'prototype') return;
    node[last] = value;
}

let written = 0;
const missing = [];
for (const file of files) {
    const code = file.replace(/\.json$/, '');
    const values = V[code];
    if (!values) {
        missing.push(code);
        continue;
    }
    if (values.length !== KEYS.length) {
        throw new Error(`${code}: expected ${KEYS.length} values, got ${values.length}`);
    }
    const full = path.join(LANG_DIR, file);
    const data = JSON.parse(fs.readFileSync(full, 'utf8'));
    KEYS.forEach((key, index) => setPath(data, key, values[index]));
    fs.writeFileSync(full, JSON.stringify(data, null, 4) + '\n', 'utf8');
    written++;
}

console.log(`Patched ${written} locale file(s).`);
if (missing.length) {
    console.log(`Missing bundle for: ${missing.join(', ')}`);
    process.exitCode = 1;
}
