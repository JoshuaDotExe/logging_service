async function handleCreateAccount(event: React.FormEvent) {
  event.preventDefault();
  const form = event.target as HTMLFormElement;
  const email = (form.elements.namedItem("email") as HTMLInputElement).value;
  const username = (form.elements.namedItem("username") as HTMLInputElement).value;
  const password = (form.elements.namedItem("password") as HTMLInputElement).value;
  const res = await fetch("/api/account", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
    },
    body: JSON.stringify({ username, email, password }),
  });
  if (!res.ok) {
    const body = await res.text();
    throw new Error(body ?? `Account creation failed (${res.status})`);
  }
}

// async function createAccount(username: string, email: string, password: string) {
//   const res = await fetch("/api/account", {
//     method: "POST",
//     headers: {
//       "Content-Type": "application/json",
//     },
//     body: JSON.stringify({ username, email, password }),
//   });

//   const body = await responseBody(res);
//   if (!res.ok) {
//     throw new Error(formatServerResponse(body ?? `Account creation failed (${res.status})`));
//   }

//   await login(username, password);
//   const detailsResponse = await getAccountDetails();
//   const details = await responseBody(detailsResponse);
//   if (!detailsResponse.ok) {
//     throw new Error(formatServerResponse(details ?? `Account lookup failed (${detailsResponse.status})`));
//   }

//   showServerResponse(details);
//   return details;
// }

export default function CreateAccountPage() {
  return (
    <div>
      <h1>Create Account Page</h1>
      <form onSubmit={handleCreateAccount}>
        <label htmlFor="email">Email:</label>
        <input type="email" id="email" name="email" />
        <label htmlFor="username">Username:</label>
        <input type="text" id="username" name="username" />
        <label htmlFor="password">Password:</label>
        <input type="password" id="password" name="password" />
        <button type="submit">Create Account</button>
      </form>
      <p>Please enter your username and password to create an account.</p>
      <button onClick={() => window.location.href = "/login"} type="button">Back to Login</button>
    </div>
  );
}