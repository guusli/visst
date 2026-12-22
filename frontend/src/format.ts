export const formatMoney = (amount: number, currency: string) =>
  new Intl.NumberFormat(undefined, { style: "currency", currency }).format(amount);

// Without the time a date is read as UTC and can land on the day before.
export const formatDate = (date: string) =>
  new Intl.DateTimeFormat(undefined, { dateStyle: "full" }).format(new Date(`${date}T00:00`));
