#!/usr/bin/env node
/**
 * One-off patch: display-menu tabs + cursor-follow zoom strings.
 *
 *   node web-nodejs/scripts/patch-display-menu-zoom-i18n.js
 */
'use strict';

const fs = require('fs');
const path = require('path');

const LANG_DIR = path.join(__dirname, '..', 'lang');

const KEYS = [
    'remote.tab_quality',
    'remote.tab_codec',
    'remote.tab_scale',
    'remote.tab_keyboard',
    'remote.scale_zoom_follow',
    'remote.scale_zoom_100',
    'remote.scale_zoom_125',
    'remote.scale_zoom_150',
    'remote.scale_zoom_200',
];

const V = {
    en: [
        'Quality',
        'Codec',
        'Scale',
        'Keyboard',
        'Zoom (follow cursor)',
        'Zoom 100%',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    pl: [
        'Jakość',
        'Kodek',
        'Skalowanie',
        'Klawiatura',
        'Powiększenie (śledź kursor)',
        'Powiększenie 100%',
        'Powiększenie 125%',
        'Powiększenie 150%',
        'Powiększenie 200%',
    ],
    de: [
        'Qualität',
        'Codec',
        'Skalierung',
        'Tastatur',
        'Zoom (Cursor folgen)',
        'Zoom 100%',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    es: [
        'Calidad',
        'Códec',
        'Escala',
        'Teclado',
        'Zoom (seguir cursor)',
        'Zoom 100%',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    fr: [
        'Qualité',
        'Codec',
        'Échelle',
        'Clavier',
        'Zoom (suivre le curseur)',
        'Zoom 100%',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    it: [
        'Qualità',
        'Codec',
        'Scala',
        'Tastiera',
        'Zoom (segui cursore)',
        'Zoom 100%',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    pt: [
        'Qualidade',
        'Codec',
        'Escala',
        'Teclado',
        'Zoom (seguir cursor)',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    nl: [
        'Kwaliteit',
        'Codec',
        'Schaal',
        'Toetsenbord',
        'Zoom (cursor volgen)',
        'Zoom 100%',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    cs: [
        'Kvalita',
        'Kodek',
        'Měřítko',
        'Klávesnice',
        'Přiblížení (sledovat kurzor)',
        'Přiblížení 100%',
        'Přiblížení 125%',
        'Přiblížení 150%',
        'Přiblížení 200%',
    ],
    ja: [
        '画質',
        'コーデック',
        'スケール',
        'キーボード',
        'ズーム（カーソル追従）',
        'ズーム 100%',
        'ズーム 125%',
        'ズーム 150%',
        'ズーム 200%',
    ],
    ko: [
        '품질',
        '코덱',
        '배율',
        '키보드',
        '확대 (커서 따라가기)',
        '확대 100%',
        '확대 125%',
        '확대 150%',
        '확대 200%',
    ],
    zh: [
        '画质',
        '编码',
        '缩放',
        '键盘',
        '放大（跟随光标）',
        '放大 100%',
        '放大 125%',
        '放大 150%',
        '放大 200%',
    ],
    'zh-TW': [
        '畫質',
        '編碼',
        '縮放',
        '鍵盤',
        '放大（跟隨游標）',
        '放大 100%',
        '放大 125%',
        '放大 150%',
        '放大 200%',
    ],
    ru: [
        'Качество',
        'Кодек',
        'Масштаб',
        'Клавиатура',
        'Увеличение (следить за курсором)',
        'Увеличение 100%',
        'Увеличение 125%',
        'Увеличение 150%',
        'Увеличение 200%',
    ],
    uk: [
        'Якість',
        'Кодек',
        'Масштаб',
        'Клавіатура',
        'Збільшення (стежити за курсором)',
        'Збільшення 100%',
        'Збільшення 125%',
        'Збільшення 150%',
        'Збільшення 200%',
    ],
    ar: [
        'الجودة',
        'الترميز',
        'المقياس',
        'لوحة المفاتيح',
        'تكبير (تتبع المؤشر)',
        'تكبير 100%',
        'تكبير 125%',
        'تكبير 150%',
        'تكبير 200%',
    ],
    da: [
        'Kvalitet',
        'Codec',
        'Skalering',
        'Tastatur',
        'Zoom (følg markør)',
        'Zoom 100%',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    fi: [
        'Laatu',
        'Koodekki',
        'Skaala',
        'Näppäimistö',
        'Zoomaus (seuraa kohdistinta)',
        'Zoomaus 100%',
        'Zoomaus 125%',
        'Zoomaus 150%',
        'Zoomaus 200%',
    ],
    hi: [
        'गुणवत्ता',
        'कोडेक',
        'स्केल',
        'कीबोर्ड',
        'ज़ूम (कर्सर का अनुसरण)',
        'ज़ूम 100%',
        'ज़ूम 125%',
        'ज़ूम 150%',
        'ज़ूम 200%',
    ],
    hu: [
        'Minőség',
        'Kodek',
        'Méretezés',
        'Billentyűzet',
        'Nagyítás (kurzor követése)',
        'Nagyítás 100%',
        'Nagyítás 125%',
        'Nagyítás 150%',
        'Nagyítás 200%',
    ],
    id: [
        'Kualitas',
        'Kodek',
        'Skala',
        'Keyboard',
        'Zoom (ikuti kursor)',
        'Zoom 100%',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    nb: [
        'Kvalitet',
        'Codec',
        'Skalering',
        'Tastatur',
        'Zoom (følg markør)',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    ro: [
        'Calitate',
        'Codec',
        'Scară',
        'Tastatură',
        'Zoom (urmărește cursorul)',
        'Zoom 100%',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    sv: [
        'Kvalitet',
        'Codec',
        'Skala',
        'Tangentbord',
        'Zoom (följ markör)',
        'Zoom 100%',
        'Zoom 125%',
        'Zoom 150%',
        'Zoom 200%',
    ],
    th: [
        'คุณภาพ',
        'โค้ดเดก',
        'สเกล',
        'แป้นพิมพ์',
        'ซูม (ตามเคอร์เซอร์)',
        'ซูม 100%',
        'ซูม 125%',
        'ซูม 150%',
        'ซูม 200%',
    ],
    tr: [
        'Kalite',
        'Kod çözücü',
        'Ölçek',
        'Klavye',
        'Yakınlaştır (imleci takip et)',
        'Yakınlaştır 100%',
        'Yakınlaştır 125%',
        'Yakınlaştır 150%',
        'Yakınlaştır 200%',
    ],
    vi: [
        'Chất lượng',
        'Codec',
        'Tỷ lệ',
        'Bàn phím',
        'Phóng to (theo con trỏ)',
        'Phóng to 100%',
        'Phóng to 125%',
        'Phóng to 150%',
        'Phóng to 200%',
    ],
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
    fs.writeFileSync(full, JSON.stringify(data, null, 2) + '\n', 'utf8');
    written++;
}

console.log(`Patched ${written} locale file(s).`);
if (missing.length) {
    console.log(`Missing bundle for: ${missing.join(', ')}`);
    process.exitCode = 1;
}
