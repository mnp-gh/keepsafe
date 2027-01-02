import { useState } from "react";
import { accountLabel, placeable, schemeName, type Account, type OneCopyRule, type Scheme } from "./gateway";
import { Icon, Sheet, explain, useNotice } from "./ui";

/**
 * The accounts a Where files go sheet lists (#573): those that can take
 * files, only among within when it names any, and a draining one already
 * checked until it is empty.
 */
export function whereAccounts(accounts: Account[], checked: string[], within?: string[]): Account[] {
  return accounts.filter(
    (account) => placeable(account) && (!within?.length || within.includes(account.id)) && (!account.draining || (checked.includes(account.id) && account.left !== 0)),
  );
}

/**
 * Why too few accounts are checked for scheme (#614), or "": coding puts at
 * most parity pieces of a Chunk on one account, as the Gateway's
 * placement.Needs counts. A draining one takes nothing.
 */
export function tooFew(scheme: Scheme | undefined, accounts: Account[], checked: string[]): string {
  if (!scheme?.parity || checked.length === 0) return "";
  const needs = Math.ceil(((scheme.data ?? 0) + scheme.parity) / scheme.parity);
  const chosen = accounts.filter((account) => checked.includes(account.id) && !account.draining).length;
  return chosen < needs ? `${schemeName(scheme)} needs ${needs} accounts, you chose ${chosen}. Some files may not move there.` : "";
}

/**
 * Whether ticked means every account (#655): none ticked, or all of them
 * one by one. Either is saved as none, so accounts added later count too.
 */
export function everyAccount(accounts: Account[], ticked: string[]): boolean {
  return ticked.length === 0 || accounts.every((account) => ticked.includes(account.id));
}

/**
 * Choosing where a Compartment's or a folder's new files go (#573): the
 * accounts checked, none meaning every one, and how One copy files go
 * among them when rule is given. least is the fewest that may be checked
 * when any are, as coded files need one per piece. scheme warns when fewer
 * are checked than it needs, and still saves (#614).
 */
export function WhereSheet(props: {
  title: string;
  about: string;
  accounts: Account[];
  checked: string[];
  rule?: OneCopyRule;
  least?: number;
  scheme?: Scheme;
  save: (accounts: string[], rule: OneCopyRule) => Promise<unknown>;
  onClose: () => void;
}) {
  const { title, about, accounts, checked, rule, least = 1, scheme, save, onClose } = props;
  const notice = useNotice();
  const [ticked, setTicked] = useState(() => checked.filter((id) => accounts.some((account) => account.id === id)));
  const [where, setWhere] = useState<OneCopyRule>(rule ?? "order");
  const [busy, setBusy] = useState(false);
  const flip = (id: string) => setTicked(ticked.includes(id) ? ticked.filter((each) => each !== id) : [...ticked, id]);
  const every = everyAccount(accounts, ticked);
  const submit = () => {
    setBusy(true);
    save(every ? [] : ticked, where).then(onClose, (err) => (setBusy(false), notice({ text: explain(err) })));
  };
  const short = !every && ticked.length < least;
  const warning = tooFew(scheme, accounts, ticked);
  const among = every ? "account" : "checked account";
  const rules: { where: OneCopyRule; label: string; reason: string }[] = [
    { where: "order", label: "The account order", reason: `Each file goes to the highest ${among} in the order with room.` },
    { where: "spread", label: "Spread evenly", reason: `Each file goes to the ${among} holding the least.` },
  ];
  return (
    <Sheet title={title} onClose={onClose}>
      <p className="sheet-body quiet">{about}</p>
      <div className="sheet-list">
        {rule && <div className="sheet-group">Accounts</div>}
        <div className="sheet-choices" role="group" aria-label="Accounts">
          <AccountRow label="Every account" reason="Accounts added later too." on={every} disabled={busy} onClick={() => setTicked([])} />
          {accounts.map((account) => (
            <AccountRow
              key={account.id}
              label={accountLabel(account)}
              reason={account.draining ? "Draining: it takes nothing new." : undefined}
              on={ticked.includes(account.id)}
              disabled={busy}
              onClick={() => flip(account.id)}
            />
          ))}
        </div>
        {rule && (
          <>
            <div className="sheet-group">Among them</div>
            <div className="sheet-choices" role="radiogroup" aria-label="Among them">
              {rules.map((each) => (
                <button key={each.where} className="sheet-item" role="radio" aria-checked={each.where === where} disabled={busy} onClick={() => setWhere(each.where)}>
                  <span className="sheet-text">
                    {each.label}
                    <span className="sheet-reason">{each.reason}</span>
                  </span>
                  {each.where === where && <Icon name="check" size={20} />}
                </button>
              ))}
            </div>
          </>
        )}
      </div>
      <p className="sheet-body sheet-warning" role="status">
        {warning}
      </p>
      <div className="sheet-actions">
        <button className="button" onClick={onClose}>
          Cancel
        </button>
        <button className="button primary" disabled={busy || short} aria-busy={busy} onClick={submit}>
          {busy ? "Saving…" : short ? `Check at least ${least}` : "Save"}
        </button>
      </div>
    </Sheet>
  );
}

function AccountRow({ label, reason, on, disabled, onClick }: { label: string; reason?: string; on: boolean; disabled: boolean; onClick: () => void }) {
  return (
    <button className="sheet-item" role="checkbox" aria-checked={on} disabled={disabled} onClick={onClick}>
      <span className="sheet-text">
        {label}
        {reason && <span className="sheet-reason">{reason}</span>}
      </span>
      {on && <Icon name="check" size={20} />}
    </button>
  );
}
