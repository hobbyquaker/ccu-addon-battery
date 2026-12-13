import {cleanup, fireEvent, render, screen, waitFor} from '@testing-library/svelte';
import {addMessages, i18n} from 'occulite-ui/i18n';
import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest';

// uPlot (the voltage chart) asks matchMedia when it is loaded
vi.hoisted(() => {
    globalThis.matchMedia ??= ((q: string) => ({matches: false, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}})) as unknown as typeof matchMedia;
});

import DeviceDetail from './DeviceDetail.svelte';
import {MESSAGES} from './messages.js';
import type {DeviceView, Profile} from './model.js';

const mp3p = (profile: Partial<Profile>, power = 'battery-or-dc'): DeviceView => ({
    interface: 'HmIP-RF',
    address: 'MP3P',
    name: 'Gong',
    rooms: [],
    model: 'HmIP-MP3P',
    power,
    voltage: 5.0,
    low_bat: false,
    unreach: false,
    first_seen: 0,
    profile: {source: 'table', power: 'battery-or-dc', table_power: 'battery-or-dc', slots: [{count: 3, type: 'C'}], ...profile},
});

const notices = {push: vi.fn()} as unknown as import('occulite-ui/notices').NoticesStore;

type Call = {url: string; method: string; body?: string};

function serve(override: Record<string, unknown> | null, model: Record<string, unknown> = {in_table: true}): Call[] {
    const calls: Call[] = [];
    vi.stubGlobal(
        'fetch',
        vi.fn(async (url: string, init?: RequestInit) => {
            const u = String(url);
            calls.push({url: u, method: init?.method ?? 'GET', body: init?.body as string | undefined});
            let body: unknown = {};
            if (u.includes('/override')) body = init?.method && init.method !== 'GET' ? {ok: true} : {override};
            else if (u.includes('api/v1/models/')) body = model;
            else if (u.includes('api/v1/samples')) body = {samples: []};
            else if (u.includes('api/v1/changes')) body = {changes: []};
            return new Response(JSON.stringify(body), {status: 200, headers: {'Content-Type': 'application/json'}});
        }),
    );
    return calls;
}

describe('DeviceDetail: the power supply choice', () => {
    beforeEach(() => {
        addMessages(MESSAGES);
        i18n.language = 'de';
        vi.stubGlobal(
            'ResizeObserver',
            class {
                observe() {}
                unobserve() {}
                disconnect() {}
            },
        );
    });
    afterEach(() => {
        cleanup();
        vi.unstubAllGlobals();
    });

    it('is automatic by default and says when it found the power supply unit', async () => {
        serve(null);
        render(DeviceDetail, {device: mp3p({power: 'external', auto: true}, 'external'), notices, onback: () => {}});
        const sel = (await screen.findByTestId('supply')) as HTMLSelectElement;
        await waitFor(() => expect(sel.value).toBe('auto'));
        expect(sel.selectedOptions[0]?.textContent).toBe('Automatisch (Netzteil)');
        expect(screen.getByTestId('supply-auto').textContent).toContain('Netzteil automatisch erkannt');
    });

    it('on its batteries: automatic (batteries), no note', async () => {
        serve(null);
        render(DeviceDetail, {device: mp3p({}), notices, onback: () => {}});
        const sel = (await screen.findByTestId('supply')) as HTMLSelectElement;
        await waitFor(() => expect(sel.value).toBe('auto'));
        expect(sel.selectedOptions[0]?.textContent).toBe('Automatisch (Batterien)');
        expect(screen.queryByTestId('supply-auto')).toBeNull();
    });

    it('the manual choice is written as the override and shown as such', async () => {
        const calls = serve({power: 'battery'});
        render(DeviceDetail, {device: mp3p({power: 'battery', source: 'override'}, 'battery'), notices, onback: () => {}});
        const sel = (await screen.findByTestId('supply')) as HTMLSelectElement;
        await waitFor(() => expect(sel.value).toBe('batteries'));
        expect(screen.queryByTestId('supply-auto')).toBeNull();

        await fireEvent.change(sel, {target: {value: 'external'}});
        await waitFor(() => expect(calls.some((c) => c.method === 'PUT' && c.url.endsWith('/override'))).toBe(true));
        expect(JSON.parse(calls.find((c) => c.method === 'PUT')!.body!)).toEqual({power: 'external'});

        await fireEvent.change(sel, {target: {value: 'auto'}});
        await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.url.endsWith('/override'))).toBe(true));
    });

    it('is not offered for a battery-only model', async () => {
        serve(null);
        render(DeviceDetail, {device: {...mp3p({power: 'battery', table_power: 'battery'}, 'battery'), model: 'HmIP-WRC2'}, notices, onback: () => {}});
        await screen.findByTestId('device-detail');
        await new Promise((r) => setTimeout(r, 20));
        expect(screen.queryByTestId('supply')).toBeNull();
    });
});

describe('DeviceDetail: the battery editor', () => {
    beforeEach(() => {
        // jsdom's <dialog> has no showModal
        HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
            this.open = true;
        };
        HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
            this.open = false;
        };
        addMessages(MESSAGES);
        i18n.language = 'de';
        vi.stubGlobal('ResizeObserver', class {
            observe() {}
            unobserve() {}
            disconnect() {}
        });
    });
    afterEach(() => {
        cleanup();
        vi.unstubAllGlobals();
    });

    it('writes the model override for all devices of the model, only what differs from the table', async () => {
        const calls = serve(null, {in_table: true, row: {power: 'battery', slots: [{count: 2, type: 'AAA'}]}, profile: {power: 'battery', slots: [{count: 2, type: 'AAA'}]}});
        const wrc2: DeviceView = {...mp3p({source: 'table', power: 'battery', table_power: 'battery', slots: [{count: 2, type: 'AAA'}]}, 'battery'), model: 'HmIP-WRC2', address: 'WRC2'};
        render(DeviceDetail, {device: wrc2, notices, onback: () => {}});
        await fireEvent.click(await screen.findByTestId('edit-batteries'));
        await fireEvent.click(await screen.findByLabelText('alle Geräte des Modells HmIP-WRC2'));
        await fireEvent.click(screen.getByTestId('editor-outdoor'));
        await fireEvent.click(screen.getByTestId('editor-save'));
        await waitFor(() => expect(calls.some((c) => c.method === 'PUT' && c.url.includes('/models/HmIP-WRC2/override'))).toBe(true));
        expect(JSON.parse(calls.find((c) => c.method === 'PUT')!.body!)).toEqual({outdoor: true});
    });
});

describe('DeviceDetail: a voltage at the low level', () => {
    beforeEach(() => {
        addMessages(MESSAGES);
        i18n.language = 'de';
        vi.stubGlobal(
            'ResizeObserver',
            class {
                observe() {}
                unobserve() {}
                disconnect() {}
            },
        );
    });
    afterEach(() => {
        cleanup();
        vi.unstubAllGlobals();
    });

    const moist = (p: Partial<DeviceView>): DeviceView => ({
        interface: 'BidCos-RF',
        address: 'WRCAPM0002',
        name: 'Bodenfeuchtesensor02',
        rooms: [],
        model: 'HB-UNI-Sen-CAP-MOIST-T',
        power: 'battery',
        voltage: 1.1,
        low_bat: false,
        unreach: false,
        first_seen: 0,
        profile: {source: 'override', power: 'battery', slots: [{count: 1, type: 'AA'}], fresh: 1.48, low: 1.1, step: 0.12},
        ...p,
    });

    it('says low and why when the device itself reports nothing', async () => {
        serve(null, {in_table: false});
        const {container} = render(DeviceDetail, {device: moist({voltage_low: true}), notices, onback: () => {}});
        expect((await screen.findByTestId('voltage-low')).textContent).toContain('Leer-Schwelle erreicht');
        expect(container.querySelector('.bat-pill.low')?.textContent).toBe('Batterie leer');
    });

    it('says no battery was measured while the battery is out, not low', async () => {
        serve(null, {in_table: false});
        const {container} = render(DeviceDetail, {device: moist({voltage: 0.4, low_bat: true, no_battery: true}), notices, onback: () => {}});
        expect((await screen.findByTestId('no-battery')).textContent).toBe('(keine Batterie gemessen)');
        expect(container.querySelector('.bat-pill.unknown')?.textContent).toBe('Unbekannt');
        expect(screen.queryByTestId('voltage-low')).toBeNull();
    });

    it('says nothing more when the device reports it too, or the voltage is above the level', async () => {
        serve(null, {in_table: false});
        const a = render(DeviceDetail, {device: moist({voltage_low: true, low_bat: true}), notices, onback: () => {}});
        await waitFor(() => expect(a.container.querySelector('.bat-pill.low')).not.toBeNull());
        expect(screen.queryByTestId('voltage-low')).toBeNull();
        cleanup();
        const b = render(DeviceDetail, {device: moist({voltage: 1.3}), notices, onback: () => {}});
        await waitFor(() => expect(b.container.querySelector('.bat-pill.ok')).not.toBeNull());
        expect(screen.queryByTestId('voltage-low')).toBeNull();
    });

    it('says where the low level comes from: set on the device, the table, the own setting', async () => {
        serve(null, {in_table: false});
        const prof = (p: Partial<Profile>) => moist({profile: {source: 'table', power: 'battery', slots: [{count: 2, type: 'AAA'}], fresh: 2.96, low: 2.1, step: 0.24, ...p}});
        render(DeviceDetail, {device: prof({low_source: 'device', low_table: 2.4}), notices, onback: () => {}});
        let o = await screen.findByTestId('low-origin');
        expect(o.textContent).toBe('(leer: am Gerät eingestellt, Batterietabelle 2,40 V)');
        expect(o.getAttribute('title')).toContain('am Gerät eingestellt');
        cleanup();
        render(DeviceDetail, {device: prof({low_source: 'device'}), notices, onback: () => {}});
        expect((await screen.findByTestId('low-origin')).textContent).toBe('(leer: am Gerät eingestellt)');
        cleanup();
        render(DeviceDetail, {device: prof({low: 2.4, low_source: 'table'}), notices, onback: () => {}});
        expect((await screen.findByTestId('low-origin')).textContent).toBe('(leer: aus der Batterietabelle)');
        cleanup();
        i18n.language = 'en';
        render(DeviceDetail, {device: prof({low: 2.2, low_source: 'override'}), notices, onback: () => {}});
        o = await screen.findByTestId('low-origin');
        expect(o.textContent).toBe('(low: your own setting)');
        cleanup();
        i18n.language = 'de';
        // the device's setting wins over the own batteries' level, which is named beside it
        render(DeviceDetail, {device: prof({low: 2.2, low_source: 'device', low_override: 2.4}), notices, onback: () => {}});
        expect((await screen.findByTestId('low-origin')).textContent).toBe('(leer: am Gerät eingestellt, eigene Batterien 2,40 V)');
        cleanup();
        render(DeviceDetail, {device: prof({low: 2.2, low_source: 'user'}), notices, onback: () => {}});
        o = await screen.findByTestId('low-origin');
        expect(o.textContent).toBe('(leer: eigener Wert)');
        expect(o.getAttribute('data-source')).toBe('user');
        cleanup();
        // an older daemon without the field: no label
        render(DeviceDetail, {device: prof({}), notices, onback: () => {}});
        await screen.findByTestId('levels');
        expect(screen.queryByTestId('low-origin')).toBeNull();
    });
});
