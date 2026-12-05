<script lang="ts">
    // The Shopping tab: which devices are low now or due within the horizon, what they need per
    // battery type against the stock at home, and what to buy - copyable as text. The stock and
    // the horizon are settings saved for next time. Below the list the batteries in stock per
    // battery size: how many, and their kind (vendor, product line, price of one), which the change
    // dialog suggests. Every size the devices take has its row there, so its stock can be entered
    // and changed whether or not the shopping list needs it now (a size drops out of the list once
    // no device of it is due).
    import {i18n, t} from 'occulite-ui/i18n';
    import type {NoticesStore} from 'occulite-ui/notices';

    import DevicePicture from './DevicePicture.svelte';
    import {get, put} from './api.js';
    import {describeSlots, formatDateTime, formatDays, parsePrice, priceInput, type DeviceForecast, type ShoppingItem, type StockKind} from './model.js';

    interface KindEdit {
        vendor: string;
        product: string;
        price: string;
    }

    let {notices, onopen}: {notices: NoticesStore; onopen?: (key: string) => void} = $props();

    let days = $state(90);
    let items = $state<ShoppingItem[]>([]);
    let devices = $state<DeviceForecast[]>([]);
    let stock = $state<Record<string, number>>({});
    let loading = $state(true);
    let error = $state('');
    let saving = $state(false);
    let settingsDays = $state(90);
    let types = $state<string[]>([]);
    let kinds = $state<Record<string, KindEdit>>({});
    let vendors = $state<string[]>([]);
    let productsByVendor = $state<Record<string, string[]>>({});

    async function load(withDays?: number) {
        try {
            const q = withDays ? `?days=${withDays}&lang=${i18n.language}` : `?lang=${i18n.language}`;
            const r = await get<{days: number; stock: Record<string, number>; kinds?: Record<string, StockKind>; types?: string[]; items: ShoppingItem[]; devices: DeviceForecast[]}>(`api/v1/shopping${q}`);
            days = r.days;
            if (!withDays) settingsDays = r.days;
            items = r.items;
            devices = r.devices;
            stock = {...r.stock};
            types = r.types ?? [];
            const k: Record<string, KindEdit> = {};
            for (const t of types) {
                const v = r.kinds?.[t];
                k[t] = {vendor: v?.vendor ?? '', product: v?.product ?? '', price: priceInput(v?.price_cents, i18n.language)};
                if (v?.vendor) void loadProducts(v.vendor);
            }
            kinds = k;
            error = '';
        } catch (e) {
            error = (e as Error).message;
        } finally {
            loading = false;
        }
    }

    $effect(() => {
        void i18n.language;
        load();
    });

    $effect(() => {
        get<{suggestions: {value: string}[]}>('api/v1/suggestions?field=vendor&limit=50')
            .then((r) => (vendors = r.suggestions.map((s) => s.value)))
            .catch(() => (vendors = []));
    });

    async function loadProducts(vendor: string): Promise<void> {
        const key = vendor.trim().toLowerCase();
        if (!key || productsByVendor[key]) return;
        try {
            const r = await get<{suggestions: {value: string}[]}>(`api/v1/suggestions?field=product&limit=50&vendor=${encodeURIComponent(vendor.trim())}`);
            productsByVendor = {...productsByVendor, [key]: r.suggestions.map((s) => s.value)};
        } catch {
            productsByVendor = {...productsByVendor, [key]: []};
        }
    }

    // what to buy of a size: the need minus the stock as entered now, not yet saved
    function buyOf(it: ShoppingItem): number {
        return Math.max(0, it.needed - (stock[it.type] ?? 0));
    }

    const kindPrices = $derived(Object.fromEntries(Object.entries(kinds).map(([k, v]) => [k, parsePrice(v.price)])));
    const kindsOk = $derived(Object.values(kindPrices).every((p) => p === undefined || (!Number.isNaN(p) && p <= 100000)));

    function clearKind(type: string) {
        kinds[type] = {vendor: '', product: '', price: ''};
        stock[type] = 0;
    }

    function kindsPayload(): Record<string, StockKind> {
        const out: Record<string, StockKind> = {};
        for (const [k, v] of Object.entries(kinds)) {
            const kind: StockKind = {};
            if (v.vendor.trim()) kind.vendor = v.vendor.trim();
            if (v.product.trim()) kind.product = v.product.trim();
            const p = kindPrices[k];
            if (p !== undefined && !Number.isNaN(p)) kind.price_cents = p;
            if (Object.keys(kind).length) out[k] = kind;
        }
        return out;
    }

    const lang = $derived(i18n.language);

    async function saveStock() {
        saving = true;
        try {
            const clean: Record<string, number> = {};
            for (const [k, v] of Object.entries(stock)) if (v > 0) clean[k] = v;
            await put('api/v1/settings', {shopping: {days, stock: clean, kinds: kindsPayload()}});
            notices.push('info', t('shopping.saved'));
            settingsDays = days;
            await load(days);
        } catch (e) {
            notices.push('error', t('Could not save: {error}', {error: (e as Error).message}));
        } finally {
            saving = false;
        }
    }

    function stateText(d: DeviceForecast): string {
        const f = d.forecast;
        if (f.state === 'low') return t('forecast.low');
        if (f.state === 'due') return t('forecast.due', {days: Math.round(-f.days_left)});
        if (f.state === 'soon') return t('forecast.soon', {days: Math.round(f.days_left)});
        return '';
    }

    function basisText(d: DeviceForecast): string {
        const f = d.forecast;
        const parts = [t('forecast.basis.' + f.basis, {lives: f.lives ?? 0, days: formatDays(f.expected_days, lang)})];
        if (f.due_at) parts.push(t('forecast.dueOn', {when: formatDateTime(f.due_at, lang)}));
        if (f.trend?.reach_low_at) parts.push(t('forecast.trend', {mv: f.trend.mv_per_day, when: formatDateTime(f.trend.reach_low_at, lang)}));
        return parts.join('\n');
    }

    const listText = $derived(
        items
            .filter((i) => buyOf(i) > 0)
            .map((i) => `${buyOf(i)}× ${i.type}`)
            .join(', '),
    );

    async function copy() {
        const lines = items.filter((i) => buyOf(i) > 0).map((i) => `${buyOf(i)}× ${i.type} (${i.devices.join(', ')})`);
        try {
            await navigator.clipboard.writeText(lines.join('\n'));
            notices.push('info', t('shopping.copied'));
        } catch {
            notices.push('error', t('shopping.copyFailed'));
        }
    }
</script>

{#if error}
    <div class="bat-banner" role="alert">{t('Could not load: {error}', {error})}</div>
{:else if loading}
    <p class="bat-empty">{t('Loading…')}</p>
{:else}
    <div class="bat-stats">
        <section class="bat-card" data-testid="shopping-list">
            <h2>{t('shopping.title')}</h2>
            <div class="bat-form">
                <label for="bat-horizon">{t('shopping.horizon')}</label>
                <select id="bat-horizon" class="hmm-select" bind:value={days} onchange={() => load(days)}>
                    {#each [30, 60, 90, 180, 365] as d (d)}<option value={d}>{t('shopping.days', {days: d})}</option>{/each}
                </select>
            </div>
            {#if items.length === 0}
                <p class="bat-empty">{t('shopping.nothing', {days})}</p>
            {:else}
                <div class="bat-table-scroll">
                    <table class="bat-plain bat-shopping">
                        <thead><tr><th>{t('change.type')}</th><th>{t('shopping.needed')}</th><th>{t('shopping.stock')}</th><th>{t('shopping.buy')}</th><th>{t('Devices')}</th></tr></thead>
                        <tbody>
                            {#each items as it (it.type)}
                                <tr>
                                    <td>{it.type}</td>
                                    <td class="bat-num">{it.needed}</td>
                                    <td><input class="hmm-input bat-stock-input" type="number" min="0" max="10000" aria-label="{it.type}: {t('shopping.stock')}" bind:value={stock[it.type]} /></td>
                                    <td class="bat-num"><strong>{buyOf(it)}</strong></td>
                                    <td class="bat-devices-cell">{it.devices.join(', ')}</td>
                                </tr>
                            {/each}
                        </tbody>
                    </table>
                </div>
                <p class="bat-muted">{listText ? t('shopping.summary', {list: listText}) : t('shopping.covered')}</p>
            {/if}
            <div class="bat-actions">
                <button type="button" class="primary" onclick={saveStock} disabled={saving || !kindsOk}>{t('shopping.save')}</button>
                <button type="button" onclick={copy} disabled={!listText}>{t('shopping.copy')}</button>
            </div>
            <p class="bat-muted">{t('shopping.stockHint')}</p>
        </section>

        <section class="bat-card" data-testid="stock-kinds">
            <h2>{t('kinds.title')}</h2>
            <p class="bat-muted">{t('kinds.hint')}</p>
            {#if types.length === 0}
                <p class="bat-empty">{t('kinds.none')}</p>
            {:else}
                <div class="bat-table-scroll">
                    <table class="bat-plain bat-kinds">
                        <thead><tr><th>{t('kinds.size')}</th><th>{t('kinds.count')}</th><th>{t('change.vendor')}</th><th>{t('change.product')}</th><th>{t('change.price')} <span class="bat-muted">(€ {t('change.price.each')})</span></th><th></th></tr></thead>
                        <tbody>
                            {#each types as ty (ty)}
                                {#if kinds[ty]}
                                    <tr data-testid="kind-{ty}">
                                        <td>{ty}</td>
                                        <td><input class="hmm-input bat-stock-input" type="number" min="0" max="10000" aria-label="{ty}: {t('kinds.count')}" bind:value={stock[ty]} /></td>
                                        <td><input class="hmm-input" type="text" maxlength="80" list="bat-kind-vendors" autocomplete="off" aria-label="{ty}: {t('change.vendor')}" placeholder={t('change.vendor.example')} bind:value={kinds[ty].vendor} onchange={() => loadProducts(kinds[ty]?.vendor ?? "")} /></td>
                                        <td><input class="hmm-input" type="text" maxlength="80" list="bat-kind-products-{ty}" autocomplete="off" aria-label="{ty}: {t('change.product')}" bind:value={kinds[ty].product} /></td>
                                        <td><input class="hmm-input bat-price-input" type="text" inputmode="decimal" maxlength="10" aria-label="{ty}: {t('change.price')}" placeholder={lang === 'de' ? '0,45' : '0.45'} bind:value={kinds[ty].price} aria-invalid={kindPrices[ty] !== undefined && (Number.isNaN(kindPrices[ty]) || (kindPrices[ty] as number) > 100000)} /></td>
                                        <td><button type="button" class="bat-kind-clear" aria-label={t('kinds.clear.label', {type: ty})} disabled={!kinds[ty].vendor && !kinds[ty].product && !kinds[ty].price && !stock[ty]} onclick={() => clearKind(ty)}>{t('kinds.clear')}</button></td>
                                    </tr>
                                {/if}
                            {/each}
                        </tbody>
                    </table>
                </div>
                <datalist id="bat-kind-vendors">
                    {#each vendors as v (v)}<option value={v}></option>{/each}
                </datalist>
                {#each types as ty (ty)}
                    <datalist id="bat-kind-products-{ty}">
                        {#each productsByVendor[(kinds[ty]?.vendor ?? '').trim().toLowerCase()] ?? [] as p (p)}<option value={p}></option>{/each}
                    </datalist>
                {/each}
                {#if !kindsOk}<p class="bat-muted" role="alert">{t('kinds.badPrice')}</p>{/if}
                <div class="bat-actions">
                    <button type="button" class="primary" onclick={saveStock} disabled={saving || !kindsOk}>{t('kinds.save')}</button>
                </div>
            {/if}
        </section>

        <section class="bat-card" data-testid="due-list">
            <h2>{t('shopping.due.title', {days})}</h2>
            {#if devices.length === 0}
                <p class="bat-empty">{t('shopping.due.none')}</p>
            {:else}
                <div class="bat-table-scroll">
                    <table class="bat-plain">
                        <thead><tr><th></th><th>{t('Name')}</th><th>{t('Model')}</th><th>{t('Batteries')}</th><th>{t('forecast.column')}</th></tr></thead>
                        <tbody>
                            {#each devices as d (d.interface + '.' + d.address)}
                                <tr>
                                    <td><DevicePicture model={d.model} src={d.image} size={20} /></td>
                                    <td><button type="button" class="bat-link" onclick={() => onopen?.(`${d.interface}.${d.address}`)}>{d.name || d.address}</button></td>
                                    <td>{d.model}</td>
                                    <td>{describeSlots(d.slots) || '–'}</td>
                                    <td><span class="bat-pill fc-{d.forecast.state}" title={basisText(d)}>{stateText(d)}</span></td>
                                </tr>
                            {/each}
                        </tbody>
                    </table>
                </div>
            {/if}
        </section>
    </div>
{/if}
