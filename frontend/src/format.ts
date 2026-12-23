export const formatMoney = (amount: number, currency: string) =>
  new Intl.NumberFormat(undefined, { style: "currency", currency }).format(amount);

// Without the time a date is read as UTC and can land on the day before.
export const formatDate = (date: string, dateStyle: "full" | "medium" = "full") =>
  new Intl.DateTimeFormat(undefined, { dateStyle }).format(new Date(`${date}T00:00`));

// The API sends four decimals; a field shows only the ones in use, and at least two.
export const amountInput = (amount: string) => amount.replace(/0{1,2}$/, "");

// Today where the user is, as a date field wants it.
export const today = () => new Date().toLocaleDateString("sv-SE");

export const formatTime = (time: string) => new Date(time).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
