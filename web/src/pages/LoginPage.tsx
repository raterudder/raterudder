import React from 'react';
import { GoogleLogin, GoogleOAuthProvider, type CredentialResponse } from '@react-oauth/google';
import AppleSignin, { type AppleAuthResponse } from 'react-apple-signin-auth';
import './LoginPage.css';

interface LoginPageProps {
    onLoginSuccess: (credentialResponse: CredentialResponse, client?: string) => void;
    onLoginError?: () => void;
    authEnabled: boolean;
    clientIDs: Record<string, string>;
}

const LoginPage: React.FC<LoginPageProps> = ({ onLoginSuccess, onLoginError, authEnabled, clientIDs }) => {
    const queryParams = typeof window !== 'undefined'
        ? new URLSearchParams(window.location.search)
        : new URLSearchParams();
    const fromParam = queryParams.get('from') || '';
    const isUtilityRequest = queryParams.has('requestUtility') || fromParam.includes('requestUtility');

    const handleAppleSuccess = (response: AppleAuthResponse) => {
        if (response.authorization && response.authorization.id_token) {
            onLoginSuccess({ credential: response.authorization.id_token }, 'apple');
        } else {
            console.error("Apple login failed: ", response);
            if (onLoginError) onLoginError();
        }
    };

    return (
        <div className="auth-page">
            <div className="auth-card">
                <h1>RateRudder</h1>
                {isUtilityRequest ? (
                    <p>
                        Log in to submit a request to add your utility, and in a few days when your utility is supported we&apos;ll shoot you an email. Having to log in is annoying, but it prevents us from getting a bunch of spam.
                    </p>
                ) : (
                    <p>To get started, sign in below.</p>
                )}

                <div className="google-btn-wrapper">
                    {authEnabled && (clientIDs["google"] || clientIDs["apple"]) ? (
                        <>
                            {clientIDs["google"] && (
                                <GoogleOAuthProvider clientId={clientIDs["google"]}>
                                    <div className="google-login-btn-container" style={{ colorScheme: 'light' }}>
                                        <GoogleLogin
                                            onSuccess={(res) => onLoginSuccess(res, 'google')}
                                            onError={onLoginError}
                                            theme="filled_blue"
                                            size="large"
                                            text="signin_with"
                                            shape="pill"
                                            width="250"
                                            auto_select
                                            use_fedcm_for_prompt={!((navigator as Navigator & { brave?: unknown }).brave)}
                                            use_fedcm_for_button={!((navigator as Navigator & { brave?: unknown }).brave)}
                                        />
                                    </div>
                                </GoogleOAuthProvider>
                            )}
                            {clientIDs["apple"] && (
                                    <AppleSignin
                                        authOptions={{
                                            clientId: clientIDs["apple"],
                                            scope: 'email',
                                            redirectURI: `${window.location.origin}/login`,
                                            state: 'state',
                                            nonce: 'nonce',
                                            usePopup: true
                                        }}
                                        uiType="dark"
                                        className="apple-auth-btn"
                                        noDefaultStyle={false}
                                        buttonExtraChildren="Sign in with Apple"
                                        onSuccess={handleAppleSuccess}
                                        onError={onLoginError || (() => {})}
                                    />
                            )}
                        </>
                    ) : (
                        <div className="auth-disabled-message">
                            {!authEnabled ? "Authentication is currently disabled." : "No login providers are configured correctly."}
                        </div>
                    )}
                </div>
                <div className="login-footer">
                    <p className="login-consent">
                        By signing in, you agree to our{' '}
                        <a href="/terms" target="_blank" rel="noopener noreferrer">Terms of Service</a> and{' '}
                        <a href="/privacy" target="_blank" rel="noopener noreferrer">Privacy Policy</a>.
                    </p>
                </div>
            </div>
        </div>
    );
};

export default LoginPage;
