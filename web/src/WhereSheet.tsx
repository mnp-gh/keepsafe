import { useState } from "react";
import { accountLabel, placeable, type Account, type OneCopyRule } from "./gateway";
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
 * Choosing where a Compartment's or a folder's new files go (#573): the
 * accounts checked, none meaning every one, and how One copy files go
 * among them when rule is given. everyAsNone saves every account checked
 * as none, so accounts added later count too; least is the fewest that
 * may be checked when any are, as coded files need one per piece.
 */
export function WhereSheet(props: {
  title: string;
  about: string;
  accounts: Account[];
  checked: string[];
  rule?: OneCopyRule;
  everyAsNone?: boolean;
  least?: number;
  save: (accounts: string[], rule: OneCopyRule) => Promise<unknown>;
  onClose: () => void;
}) {
  const { title, about, accounts, checked, rule, everyAsNone, least = 1, save, onClose } = props;
  const notice = useNotice();
  const [ticked, setTicked] = useState(() => checked.filter((id) => accounts.some((account) => account.id === id)));
  const [where, setWhere] = useState<OneCopyRule>(rule ?? "order");
  const [busy, setBusy] = useState(false);
  const flip = (id: string) => setTicked(ticked.includes(id) ? ticked.filter((each) => each !== id) : [...ticked, id]);
  const submit = () => {
    setBusy(true);
    const every = everyAsNone && accounts.every((account) => ticked.includes(account.id));
    save(every ? [] : ticked, where).then(onClose, (err) => (setBusy(false), notice({ text: explain(err) })));
  };
  const short = ticked.length > 0 && ticked.length < least;
  const among = ticked.length === 0 ? "account" : "checked account";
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
          {accounts.map((account) => {
            const on = ticked.includes(account.id);
            return (
              <button key={account.id} className="sheet-item" role="checkbox" aria-checked={on} disabled={busy} onClick={() => flip(account.id)}>
                <span className="sheet-text">
                  {accountLabel(account)}
                  {account.draining && <span className="sheet-reason">Draining: it takes nothing new.</span>}
                </span>
                {on && <Icon name="check" size={20} />}
              </button>
            );
          })}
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
      <div className="sheet-actions">
        <button className="button" onClick={onClose}>
          Cancel
        </button>
        <button className="button primary" disabled={busy || short} aria-busy={busy} onClick={submit}>
          {busy ? "Saving…" : short ? `Check at least ${least}, or none` : "Save"}
        </button>
      </div>
    </Sheet>
  );
}
