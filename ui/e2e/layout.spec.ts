import {expect, test, type Locator, type Page} from '@playwright/test';

// The Shopping tab keeps its shape with a long device list (reported from a system with many
// devices per battery size): the list's table stays inside its card and the page, the device names
// wrap instead of being cut, and no select or input is lower than a line of its own text. The
// shopping answer is the server's own with the items replaced, so the widths do not depend on the
// fake system's few devices.

const ITEMS = [
    {type: 'LR44', needed: 14, stock: 7, buy: 7, devices: ['Drehgriff Esszimmerfenster links', 'Drehgriff Gaesteklofenster', 'Drehgriff Hobbyraumfenster', 'Drehgriff Werkstattfenster', 'Drehgriff Balkontuer', 'Briefkastenschlitz', 'Briefkastendeckel']},
    {type: 'AAA', needed: 16, stock: 14, buy: 2, devices: ['Waschmaschinenprogrammschalter', 'Glasbruchsensor Kellertuer', 'Raumthermostat Kueche', 'Raumthermostat Gaesteklo', 'Raumthermostat Buegelzimmer', 'Raumthermostat Werkstatt', 'Raumthermostat Ankleidezimmer', 'Raumthermostat Buehne']},
    {type: 'AA', needed: 8, stock: 14, buy: 0, devices: ['Luftfeuchtigkeit-Temperatursensor Oelraum', 'Luftfeuchtigkeit-Temperatursensor Heizungsraum', 'Hausanschluss-Strom']},
    {type: 'CR2032', needed: 1, stock: 6, buy: 0, devices: ['Heizungsschliesserkontaktschnittstelle']},
];

async function openShopping(page: Page) {
    await page.route('**/api/v1/shopping*', async (route) => {
        const response = await route.fetch();
        await route.fulfill({response, json: {...(await response.json()), items: ITEMS, stock: Object.fromEntries(ITEMS.map((i) => [i.type, i.stock]))}});
    });
    await page.goto('./');
    await page.getByRole('tab', {name: 'Einkauf'}).click();
    await expect(page.getByTestId('shopping-list').getByRole('table')).toBeVisible();
}

/** Nothing inside the element is wider than it: no child runs out of it, nothing to scroll. */
async function expectNoOverflow(el: Locator) {
    const {scroll, client} = await el.evaluate((e) => ({scroll: e.scrollWidth, client: e.clientWidth}));
    expect(scroll, 'content width').toBeLessThanOrEqual(client);
}

/** Every visible select and text-like input is at least as high inside as a line of its text. */
async function expectControlsFitTheirText(scope: Locator) {
    const tooLow = await scope.locator('select, input:not([type=checkbox]):not([type=radio])').evaluateAll((els) =>
        els
            .filter((e) => (e as HTMLElement).offsetParent !== null)
            .map((e) => {
                const cs = getComputedStyle(e);
                const inner = e.clientHeight - parseFloat(cs.paddingTop) - parseFloat(cs.paddingBottom);
                const line = cs.lineHeight === 'normal' ? parseFloat(cs.fontSize) * 1.2 : parseFloat(cs.lineHeight);
                return {id: e.id || e.getAttribute('aria-label') || e.tagName, inner, line};
            })
            .filter((c) => c.inner + 0.5 < c.line),
    );
    expect(tooLow).toEqual([]);
}

for (const width of [360, 760, 1150]) {
    test(`the shopping list stays inside its card at ${width} px`, async ({page}) => {
        await page.setViewportSize({width, height: 800});
        await openShopping(page);
        const card = page.getByTestId('shopping-list');

        // the page does not scroll sideways, and neither does the tab
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
        await expectNoOverflow(page.locator('.bat-stats'));
        // the table is inside the card, without a scroll bar of its own
        await expectNoOverflow(card);
        await expectNoOverflow(card.locator('.bat-table-scroll'));
        const cardBox = (await card.boundingBox())!;
        const tableBox = (await card.getByRole('table').boundingBox())!;
        expect(tableBox.x + tableBox.width).toBeLessThanOrEqual(cardBox.x + cardBox.width);

        // the device names wrap: the last one is there in full, not cut
        const cell = card.getByRole('cell', {name: /Briefkastendeckel/});
        await expectNoOverflow(cell);
        if (width < 1000) expect((await cell.boundingBox())!.height).toBeGreaterThan(30);
        // and get a readable width, on a phone the card's
        expect((await cell.boundingBox())!.width).toBeGreaterThan(200);

        // the other cards of the tab hold their tables too (a narrow one scrolls inside its card)
        await expectNoOverflow(page.getByTestId('stock-kinds'));
        await expectNoOverflow(page.getByTestId('due-list'));

        await expectControlsFitTheirText(page.locator('.bat-stats'));
    });
}

test('the period select shows its text in full', async ({page}) => {
    await openShopping(page);
    const select = page.locator('#bat-horizon');
    await expect(select).toHaveValue('90');
    const box = await select.evaluate((e) => {
        const cs = getComputedStyle(e);
        return {inner: e.clientHeight - parseFloat(cs.paddingTop) - parseFloat(cs.paddingBottom), font: parseFloat(cs.fontSize)};
    });
    expect(box.inner).toBeGreaterThanOrEqual(Math.ceil(box.font * 1.2));
});

test('the selects and inputs of the other pages fit their text', async ({page}) => {
    await page.goto('./');
    // a device's page with its battery editor, and the change dialog
    await page.getByRole('button', {name: 'WRC2A', exact: true}).click();
    await expect(page.getByTestId('device-detail')).toBeVisible();
    await expectControlsFitTheirText(page.getByTestId('device-detail'));
    await page.getByRole('button', {name: 'Gewechselt …'}).click();
    const dlg = page.getByTestId('change-dialog');
    await expect(dlg).toBeVisible();
    await expectControlsFitTheirText(dlg);
    await dlg.getByRole('button', {name: 'Abbrechen'}).click();

});
