import {expect, test, type APIRequestContext, type Page} from '@playwright/test';

// The batteries in stock per size on the Shopping tab, against the real API: entered, saved,
// suggested by the change dialog for a slot of that size, and cleared again. The server's state
// is shared: every test starts and ends with no kinds.

const API = 'api/v1';
const H = {'X-CCU-Addon-Request': '1'};

async function clean(request: APIRequestContext) {
    await request.put(`${API}/settings`, {headers: H, data: {shopping: {days: 90, stock: {}, kinds: {}}}});
}

async function openShopping(page: Page) {
    await page.goto('./');
    await page.getByRole('tab', {name: 'Einkauf'}).click();
    await expect(page.getByTestId('stock-kinds')).toBeVisible();
}

async function openChangeDialog(page: Page, address: string) {
    await page.goto('./');
    await page.getByRole('button', {name: address, exact: true}).click();
    await expect(page.getByTestId('device-detail')).toBeVisible();
    await page.getByRole('button', {name: 'Gewechselt …'}).click();
    const dlg = page.getByTestId('change-dialog');
    await expect(dlg).toBeVisible();
    return dlg;
}

test.beforeEach(async ({request}) => {
    await clean(request);
});
test.afterAll(async ({request}) => {
    await clean(request);
});

test('a kind in stock is the change dialog suggestion, until it is cleared', async ({page, request}) => {
    await openShopping(page);
    const row = page.getByTestId('kind-AAA');
    await expect(row).toBeVisible();
    await row.getByLabel('AAA: Hersteller').fill('Varta');
    await row.getByLabel('AAA: Typ').fill('Longlife Power');
    await row.getByLabel('AAA: Preis').fill('0,45');
    await page.getByRole('button', {name: 'Batterien im Vorrat speichern'}).click();
    await expect(page.getByText('Gespeichert.')).toBeVisible();
    // the phone's width: nothing scrolls sideways
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);

    await expect.poll(async () => (await (await request.get(`${API}/settings`)).json()).shopping.kinds).toEqual({AAA: {vendor: 'Varta', product: 'Longlife Power', price_cents: 45}});

    // a reload shows what was saved
    await openShopping(page);
    await expect(page.getByTestId('kind-AAA').getByLabel('AAA: Hersteller')).toHaveValue('Varta');
    await expect(page.getByTestId('kind-AAA').getByLabel('AAA: Preis')).toHaveValue('0,45');

    // the HmIP-WRC2 takes 2x AAA: the dialog suggests the kind in stock
    let dlg = await openChangeDialog(page, 'WRC2A');
    await expect(dlg.getByLabel('Hersteller', {exact: true})).toHaveValue('Varta');
    await expect(dlg.getByLabel('Typ', {exact: true})).toHaveValue('Longlife Power');
    await expect(dlg.getByLabel('Preis', {exact: true})).toHaveValue('0,45');
    await expect(dlg.getByTestId('change-from-stock')).toContainText('Vorschlag aus dem Vorrat');
    await expect(dlg).toContainText('aus dem Vorrat');
    await dlg.getByRole('button', {name: 'Abbrechen'}).click();
    await expect(dlg).toBeHidden();

    // cleared on the Shopping tab: no suggestion any more
    await openShopping(page);
    await page.getByRole('button', {name: 'Batterien im Vorrat für AAA leeren'}).click();
    await expect(page.getByTestId('kind-AAA').getByLabel('AAA: Hersteller')).toHaveValue('');
    await page.getByRole('button', {name: 'Batterien im Vorrat speichern'}).click();
    await expect.poll(async () => (await (await request.get(`${API}/settings`)).json()).shopping.kinds).toEqual({});

    dlg = await openChangeDialog(page, 'WRC2A');
    await expect(dlg.getByLabel('Hersteller', {exact: true})).toHaveValue('');
    await expect(dlg.getByTestId('change-from-stock')).toHaveCount(0);
    await dlg.getByRole('button', {name: 'Abbrechen'}).click();
});

test('saving the stock count keeps the kinds', async ({page, request}) => {
    await request.put(`${API}/settings`, {headers: H, data: {shopping: {days: 90, stock: {}, kinds: {AAA: {vendor: 'Ansmann'}}}}});
    // an older client sends shopping without kinds
    await request.put(`${API}/settings`, {headers: H, data: {shopping: {days: 90, stock: {AAA: 2}}}});
    expect((await (await request.get(`${API}/settings`)).json()).shopping.kinds).toEqual({AAA: {vendor: 'Ansmann'}});
    await openShopping(page);
    await expect(page.getByTestId('kind-AAA').getByLabel('AAA: Hersteller')).toHaveValue('Ansmann');
    await expect(page.getByTestId('kind-AAA').getByLabel('AAA: Typ')).toHaveValue('');
});

test('the stock of a size no device needs now stays on the tab and can be changed', async ({page, request}) => {
    // reported: after a CR2032 was changed its device was no longer due, the size dropped out
    // of the shopping list and with it the only field for its stock. Every size has its count in
    // the batteries in stock, needed now or not; a stock of a size no device takes stays as well.
    await request.put(`${API}/settings`, {headers: H, data: {shopping: {days: 90, stock: {CR2032: 6}, kinds: {}}}});
    await openShopping(page);
    // the fake system's devices are not due: the shopping list has no rows to enter a stock in
    await expect(page.getByTestId('shopping-list').getByRole('table')).toHaveCount(0);
    const cr = page.getByTestId('kind-CR2032');
    await expect(cr.getByLabel('CR2032: Anzahl')).toHaveValue('6');
    await cr.getByLabel('CR2032: Anzahl').fill('5');
    const aaa = page.getByTestId('kind-AAA');
    await aaa.getByLabel('AAA: Anzahl').fill('8');
    await page.getByRole('button', {name: 'Batterien im Vorrat speichern'}).click();
    await expect(page.getByText('Gespeichert.')).toBeVisible();
    await expect.poll(async () => (await (await request.get(`${API}/settings`)).json()).shopping.stock).toEqual({AAA: 8, CR2032: 5});

    await openShopping(page);
    await expect(page.getByTestId('kind-AAA').getByLabel('AAA: Anzahl')).toHaveValue('8');
    await expect(page.getByTestId('kind-CR2032').getByLabel('CR2032: Anzahl')).toHaveValue('5');

    // Clear empties the whole row, the count with it
    await page.getByRole('button', {name: 'Batterien im Vorrat für CR2032 leeren'}).click();
    await expect(page.getByTestId('kind-CR2032').getByLabel('CR2032: Anzahl')).toHaveValue('0');
    await page.getByRole('button', {name: 'Batterien im Vorrat speichern'}).click();
    await expect.poll(async () => (await (await request.get(`${API}/settings`)).json()).shopping.stock).toEqual({AAA: 8});
});

test('a recorded change takes its batteries off the stock, deleting it gives them back', async ({page, request}) => {
    await request.put(`${API}/settings`, {headers: H, data: {shopping: {days: 90, stock: {AAA: 5}, kinds: {}}}});
    // the HmIP-WRC2 takes 2x AAA: the dialog fills the slot, Buchen records it
    const dlg = await openChangeDialog(page, 'WRC2A');
    await dlg.getByRole('button', {name: 'Buchen'}).click();
    await expect(dlg).toBeHidden();
    await expect.poll(async () => (await (await request.get(`${API}/settings`)).json()).shopping.stock).toEqual({AAA: 3});
    await openShopping(page);
    await expect(page.getByTestId('kind-AAA').getByLabel('AAA: Anzahl')).toHaveValue('3');

    // deleted again: the two come back
    const list = await (await request.get(`${API}/changes?status=accepted&limit=500`)).json();
    const c = list.changes.find((x: {address: string; source: string}) => x.address === 'WRC2A' && x.source === 'manual');
    expect(c).toBeTruthy();
    expect((await request.delete(`${API}/changes/${c.id}`, {headers: H})).ok()).toBe(true);
    await expect.poll(async () => (await (await request.get(`${API}/settings`)).json()).shopping.stock).toEqual({AAA: 5});
});
